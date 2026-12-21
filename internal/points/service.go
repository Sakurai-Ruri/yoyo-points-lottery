package points

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"miniso-yoyo-lottery/internal/sqliteutil"
)

const (
	TypeRegisterGrant = "REGISTER_GRANT"
	TypeDrawDeduct    = "DRAW_DEDUCT"
	TypeAutoRefund    = "AUTO_REFUND"
	TypeUserRefund    = "USER_REFUND"
)

var (
	ErrInsufficientPoints = errors.New("积分不足")
	ErrInvalidAmount      = errors.New("积分变动必须为正整数")
	ErrInvalidBizNo       = errors.New("业务单号不能为空")
)

type Ledger struct {
	ID           int64     `json:"id"`
	MemberID     int64     `json:"member_id"`
	BizNo        string    `json:"biz_no"`
	ChangeAmount int64     `json:"change_amount"`
	Type         string    `json:"type"`
	Remark       string    `json:"remark"`
	CreatedAt    time.Time `json:"created_at"`
}

type Summary struct {
	TotalAccounts      int64 `json:"total_accounts"`
	TotalBalance       int64 `json:"total_balance"`
	TotalLedgerSum     int64 `json:"total_ledger_sum"`
	TotalRegisterGrant int64 `json:"total_register_grant"`
	TotalDrawDeduct    int64 `json:"total_draw_deduct"`
	TotalAutoRefund    int64 `json:"total_auto_refund"`
	TotalUserRefund    int64 `json:"total_user_refund"`
	LedgerCount        int64 `json:"ledger_count"`
}

// Service owns points.db exclusively. All balance changes are paired with an
// immutable ledger row guarded by UNIQUE(biz_no) for idempotency.
type Service struct {
	db *sql.DB
}

func NewService(dbPath string) (*Service, error) {
	conn, err := sqliteutil.Open(dbPath)
	if err != nil {
		return nil, err
	}
	s := &Service{db: conn}
	if err := s.migrate(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return s, nil
}

func (s *Service) Close() error {
	return s.db.Close()
}

func (s *Service) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS point_accounts (
			member_id INTEGER PRIMARY KEY,
			balance INTEGER NOT NULL CHECK(balance >= 0),
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS point_ledgers (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			member_id INTEGER NOT NULL,
			biz_no TEXT NOT NULL UNIQUE,
			change_amount INTEGER NOT NULL,
			type TEXT NOT NULL,
			remark TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_point_ledgers_member ON point_ledgers(member_id, id DESC);`,
	}
	for _, ddl := range stmts {
		if _, err := s.db.Exec(ddl); err != nil {
			return fmt.Errorf("points migrate: %w", err)
		}
	}
	return nil
}

// Grant idempotently adds points using bizNo. Returns (newBalance, alreadyProcessed, error).
func (s *Service) Grant(ctx context.Context, memberID int64, amount int64, bizNo, typ, remark string) (int64, bool, error) {
	if amount <= 0 {
		return 0, false, ErrInvalidAmount
	}
	if strings.TrimSpace(bizNo) == "" {
		return 0, false, ErrInvalidBizNo
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO point_ledgers (member_id, biz_no, change_amount, type, remark, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		memberID, bizNo, amount, typ, remark, now,
	)
	if err != nil {
		if isUniqueConstraint(err) {
			bal, qerr := s.getBalanceTx(ctx, tx, memberID)
			return bal, true, qerr
		}
		return 0, false, err
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO point_accounts (member_id, balance, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(member_id) DO UPDATE SET balance = balance + excluded.balance, updated_at = excluded.updated_at
	`, memberID, amount, now)
	if err != nil {
		return 0, false, err
	}

	bal, err := s.getBalanceTx(ctx, tx, memberID)
	if err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return bal, false, nil
}

// Deduct atomically verifies balance >= amount and deducts points with idempotency on bizNo.
func (s *Service) Deduct(ctx context.Context, memberID int64, amount int64, bizNo, remark string) (int64, bool, error) {
	if amount <= 0 {
		return 0, false, ErrInvalidAmount
	}
	if strings.TrimSpace(bizNo) == "" {
		return 0, false, ErrInvalidBizNo
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC().Format(time.RFC3339Nano)
	// Insert ledger first so duplicate bizNo is rejected immediately.
	_, err = tx.ExecContext(ctx,
		`INSERT INTO point_ledgers (member_id, biz_no, change_amount, type, remark, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		memberID, bizNo, -amount, TypeDrawDeduct, remark, now,
	)
	if err != nil {
		if isUniqueConstraint(err) {
			bal, qerr := s.getBalanceTx(ctx, tx, memberID)
			return bal, true, qerr
		}
		return 0, false, err
	}

	res, err := tx.ExecContext(ctx,
		`UPDATE point_accounts SET balance = balance - ?, updated_at = ? WHERE member_id = ? AND balance >= ?`,
		amount, now, memberID, amount,
	)
	if err != nil {
		return 0, false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	if affected == 0 {
		// Rolling back also rolls back the ledger row inserted above.
		return 0, false, ErrInsufficientPoints
	}

	bal, err := s.getBalanceTx(ctx, tx, memberID)
	if err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return bal, false, nil
}

// Refund idempotently returns points (used for both R4 auto-refund and user-initiated refund).
func (s *Service) Refund(ctx context.Context, memberID int64, amount int64, bizNo, typ, remark string) (int64, bool, error) {
	return s.Grant(ctx, memberID, amount, bizNo, typ, remark)
}

func (s *Service) GetBalance(ctx context.Context, memberID int64) (int64, error) {
	return s.getBalanceTx(ctx, s.db, memberID)
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Service) getBalanceTx(ctx context.Context, q queryRower, memberID int64) (int64, error) {
	var bal int64
	err := q.QueryRowContext(ctx, `SELECT balance FROM point_accounts WHERE member_id = ?`, memberID).Scan(&bal)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return bal, err
}

func (s *Service) ListLedgers(ctx context.Context, memberID int64, limit int) ([]Ledger, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, member_id, biz_no, change_amount, type, remark, created_at
		 FROM point_ledgers WHERE member_id = ? ORDER BY id DESC LIMIT ?`,
		memberID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Ledger, 0)
	for rows.Next() {
		var l Ledger
		var ts string
		if err := rows.Scan(&l.ID, &l.MemberID, &l.BizNo, &l.ChangeAmount, &l.Type, &l.Remark, &ts); err != nil {
			return nil, err
		}
		l.CreatedAt, _ = time.Parse(time.RFC3339Nano, ts)
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Service) Summary(ctx context.Context) (Summary, error) {
	var sum Summary
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(balance), 0) FROM point_accounts`,
	).Scan(&sum.TotalAccounts, &sum.TotalBalance)
	if err != nil {
		return Summary{}, err
	}
	err = s.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(change_amount), 0),
			COALESCE(SUM(CASE WHEN type = ? THEN change_amount ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN type = ? THEN -change_amount ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN type = ? THEN change_amount ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN type = ? THEN change_amount ELSE 0 END), 0)
		FROM point_ledgers
	`, TypeRegisterGrant, TypeDrawDeduct, TypeAutoRefund, TypeUserRefund).Scan(
		&sum.LedgerCount,
		&sum.TotalLedgerSum,
		&sum.TotalRegisterGrant,
		&sum.TotalDrawDeduct,
		&sum.TotalAutoRefund,
		&sum.TotalUserRefund,
	)
	if err != nil {
		return Summary{}, err
	}
	return sum, nil
}

func (s *Service) Reset(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM point_ledgers; DELETE FROM point_accounts; DELETE FROM sqlite_sequence WHERE name='point_ledgers';`)
	return err
}

func isUniqueConstraint(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "constraint failed: UNIQUE")
}

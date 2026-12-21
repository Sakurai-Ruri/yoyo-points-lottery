package inventory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"miniso-yoyo-lottery/internal/sqliteutil"
)

const (
	LedgerDeduct  = "DEDUCT"
	LedgerRestore = "RESTORE"
)

var (
	ErrOutOfStock  = errors.New("奖品库存不足")
	ErrNotFound    = errors.New("奖品不存在")
	ErrSystemFault = errors.New("库存中心模拟故障（已注入异常）")
)

type PrizeStock struct {
	PrizeID    string    `json:"prize_id"`
	Name       string    `json:"name"`
	Tier       string    `json:"tier"`
	IsPhysical bool      `json:"is_physical"`
	TotalStock int64     `json:"total_stock"` // -1 means unlimited
	Stock      int64     `json:"stock"`       // -1 means unlimited
	UpdatedAt  time.Time `json:"updated_at"`
}

type InitItem struct {
	PrizeID    string
	Name       string
	Tier       string
	IsPhysical bool
	TotalStock int64
}

type SummaryItem struct {
	PrizeID    string `json:"prize_id"`
	Name       string `json:"name"`
	Tier       string `json:"tier"`
	IsPhysical bool   `json:"is_physical"`
	TotalStock int64  `json:"total_stock"`
	Stock      int64  `json:"stock"`
	Issued     int64  `json:"issued"`
}

// Service owns inventory.db exclusively.
type Service struct {
	db          *sql.DB
	injectFault atomic.Bool
}

func NewService(dbPath string, defaults []InitItem) (*Service, error) {
	conn, err := sqliteutil.Open(dbPath)
	if err != nil {
		return nil, err
	}
	s := &Service{db: conn}
	if err := s.migrate(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := s.seedIfEmpty(context.Background(), defaults); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return s, nil
}

func (s *Service) Close() error {
	return s.db.Close()
}

// SetInjectFault toggles simulated downstream failure for demonstrating R4 automatic point refund.
func (s *Service) SetInjectFault(enabled bool) {
	s.injectFault.Store(enabled)
}

func (s *Service) IsInjectFault() bool {
	return s.injectFault.Load()
}

func (s *Service) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS prize_stocks (
			prize_id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			tier TEXT NOT NULL,
			is_physical INTEGER NOT NULL,
			total_stock INTEGER NOT NULL,
			stock INTEGER NOT NULL CHECK(stock >= -1),
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS stock_ledgers (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			prize_id TEXT NOT NULL,
			biz_no TEXT NOT NULL UNIQUE,
			change_amount INTEGER NOT NULL,
			type TEXT NOT NULL,
			remark TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		);`,
	}
	for _, ddl := range stmts {
		if _, err := s.db.Exec(ddl); err != nil {
			return fmt.Errorf("inventory migrate: %w", err)
		}
	}
	return nil
}

func (s *Service) seedIfEmpty(ctx context.Context, items []InitItem) error {
	var cnt int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM prize_stocks`).Scan(&cnt); err != nil {
		return err
	}
	if cnt > 0 {
		return nil
	}
	return s.Reset(ctx, items)
}

func (s *Service) Reset(ctx context.Context, items []InitItem) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM stock_ledgers; DELETE FROM prize_stocks; DELETE FROM sqlite_sequence WHERE name='stock_ledgers';`); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, it := range items {
		isPhys := 0
		if it.IsPhysical {
			isPhys = 1
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO prize_stocks (prize_id, name, tier, is_physical, total_stock, stock, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			it.PrizeID, it.Name, it.Tier, isPhys, it.TotalStock, it.TotalStock, now,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Service) List(ctx context.Context) ([]PrizeStock, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT prize_id, name, tier, is_physical, total_stock, stock, updated_at FROM prize_stocks`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PrizeStock
	for rows.Next() {
		var p PrizeStock
		var isPhys int
		var ts string
		if err := rows.Scan(&p.PrizeID, &p.Name, &p.Tier, &isPhys, &p.TotalStock, &p.Stock, &ts); err != nil {
			return nil, err
		}
		p.IsPhysical = isPhys == 1
		p.UpdatedAt, _ = time.Parse(time.RFC3339Nano, ts)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) GetMap(ctx context.Context) (map[string]PrizeStock, error) {
	list, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	m := make(map[string]PrizeStock, len(list))
	for _, p := range list {
		m[p.PrizeID] = p
	}
	return m, nil
}

// Deduct atomically decrements stock using WHERE stock > 0 so overselling is impossible.
// Returns (remainingStock, alreadyProcessed, error).
func (s *Service) Deduct(ctx context.Context, prizeID, bizNo, remark string) (int64, bool, error) {
	if s.injectFault.Load() {
		return 0, false, ErrSystemFault
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()

	var isPhys int
	var stock int64
	err = tx.QueryRowContext(ctx, `SELECT is_physical, stock FROM prize_stocks WHERE prize_id = ?`, prizeID).Scan(&isPhys, &stock)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, ErrNotFound
	}
	if err != nil {
		return 0, false, err
	}
	// Non-physical prize ("谢谢参与") has unlimited stock.
	if isPhys == 0 {
		return -1, false, tx.Commit()
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO stock_ledgers (prize_id, biz_no, change_amount, type, remark, created_at) VALUES (?, ?, -1, ?, ?, ?)`,
		prizeID, bizNo, LedgerDeduct, remark, now,
	)
	if err != nil {
		if isUniqueConstraint(err) {
			_ = tx.QueryRowContext(ctx, `SELECT stock FROM prize_stocks WHERE prize_id = ?`, prizeID).Scan(&stock)
			return stock, true, nil
		}
		return 0, false, err
	}

	res, err := tx.ExecContext(ctx,
		`UPDATE prize_stocks SET stock = stock - 1, updated_at = ? WHERE prize_id = ? AND stock > 0`,
		now, prizeID,
	)
	if err != nil {
		return 0, false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	if affected == 0 {
		return 0, false, ErrOutOfStock
	}

	if err := tx.QueryRowContext(ctx, `SELECT stock FROM prize_stocks WHERE prize_id = ?`, prizeID).Scan(&stock); err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return stock, false, nil
}

// Restore idempotently puts 1 unit back into stock when a winning unshipped order is refunded.
func (s *Service) Restore(ctx context.Context, prizeID, bizNo, remark string) (int64, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()

	var isPhys int
	var stock int64
	err = tx.QueryRowContext(ctx, `SELECT is_physical, stock FROM prize_stocks WHERE prize_id = ?`, prizeID).Scan(&isPhys, &stock)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, ErrNotFound
	}
	if err != nil {
		return 0, false, err
	}
	if isPhys == 0 {
		return -1, false, tx.Commit()
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO stock_ledgers (prize_id, biz_no, change_amount, type, remark, created_at) VALUES (?, ?, 1, ?, ?, ?)`,
		prizeID, bizNo, LedgerRestore, remark, now,
	)
	if err != nil {
		if isUniqueConstraint(err) {
			_ = tx.QueryRowContext(ctx, `SELECT stock FROM prize_stocks WHERE prize_id = ?`, prizeID).Scan(&stock)
			return stock, true, nil
		}
		return 0, false, err
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE prize_stocks SET stock = stock + 1, updated_at = ? WHERE prize_id = ?`,
		now, prizeID,
	); err != nil {
		return 0, false, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT stock FROM prize_stocks WHERE prize_id = ?`, prizeID).Scan(&stock); err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return stock, false, nil
}

func (s *Service) Summary(ctx context.Context) ([]SummaryItem, error) {
	list, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SummaryItem, 0, len(list))
	for _, p := range list {
		var issued int64
		if p.IsPhysical {
			issued = p.TotalStock - p.Stock
		}
		out = append(out, SummaryItem{
			PrizeID:    p.PrizeID,
			Name:       p.Name,
			Tier:       p.Tier,
			IsPhysical: p.IsPhysical,
			TotalStock: p.TotalStock,
			Stock:      p.Stock,
			Issued:     issued,
		})
	}
	return out, nil
}

func isUniqueConstraint(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "constraint failed: UNIQUE")
}

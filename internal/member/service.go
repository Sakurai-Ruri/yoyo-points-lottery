package member

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"miniso-yoyo-lottery/internal/sqliteutil"
)

var (
	ErrPhoneExists = errors.New("该手机号已注册，不可重复注册")
	ErrInvalidPhone = errors.New("手机号不能为空")
	ErrNotFound    = errors.New("会员不存在")
)

type Member struct {
	ID        int64     `json:"id"`
	Phone     string    `json:"phone"`
	Nickname  string    `json:"nickname"`
	CreatedAt time.Time `json:"created_at"`
}

// Service owns member.db exclusively. External packages cannot access the DB directly.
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
	ddl := `
	CREATE TABLE IF NOT EXISTS members (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		phone TEXT NOT NULL UNIQUE,
		nickname TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL
	);`
	if _, err := s.db.Exec(ddl); err != nil {
		return fmt.Errorf("member migrate: %w", err)
	}
	return nil
}

// Register creates a new member. Duplicate phone returns ErrPhoneExists without creating a duplicate row.
func (s *Service) Register(ctx context.Context, phone, nickname string) (Member, error) {
	phone = strings.TrimSpace(phone)
	if phone == "" {
		return Member{}, ErrInvalidPhone
	}
	nickname = strings.TrimSpace(nickname)
	if nickname == "" {
		tail := phone
		if len(tail) > 4 {
			tail = tail[len(tail)-4:]
		}
		nickname = "YOYO玩家" + tail
	}

	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO members (phone, nickname, created_at) VALUES (?, ?, ?)`,
		phone, nickname, now.Format(time.RFC3339Nano),
	)
	if err != nil {
		if isUniqueConstraint(err) {
			return Member{}, ErrPhoneExists
		}
		return Member{}, fmt.Errorf("member insert: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Member{}, err
	}
	return Member{ID: id, Phone: phone, Nickname: nickname, CreatedAt: now}, nil
}

func (s *Service) GetByID(ctx context.Context, id int64) (Member, error) {
	var m Member
	var ts string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, phone, nickname, created_at FROM members WHERE id = ?`, id,
	).Scan(&m.ID, &m.Phone, &m.Nickname, &ts)
	if errors.Is(err, sql.ErrNoRows) {
		return Member{}, ErrNotFound
	}
	if err != nil {
		return Member{}, err
	}
	m.CreatedAt, _ = time.Parse(time.RFC3339Nano, ts)
	return m, nil
}

func (s *Service) GetByPhone(ctx context.Context, phone string) (Member, error) {
	var m Member
	var ts string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, phone, nickname, created_at FROM members WHERE phone = ?`, strings.TrimSpace(phone),
	).Scan(&m.ID, &m.Phone, &m.Nickname, &ts)
	if errors.Is(err, sql.ErrNoRows) {
		return Member{}, ErrNotFound
	}
	if err != nil {
		return Member{}, err
	}
	m.CreatedAt, _ = time.Parse(time.RFC3339Nano, ts)
	return m, nil
}

func (s *Service) Count(ctx context.Context) (int64, error) {
	var c int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM members`).Scan(&c)
	return c, err
}

func (s *Service) Reset(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM members; DELETE FROM sqlite_sequence WHERE name='members';`)
	return err
}

func isUniqueConstraint(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "constraint failed: UNIQUE")
}

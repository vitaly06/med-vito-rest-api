package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrBannerNotFound = errors.New("banner: not found")

type BannerPG struct {
	pool *pgxpool.Pool
}

func NewBannerPG(pool *pgxpool.Pool) *BannerPG {
	return &BannerPG{pool: pool}
}

// BannerRow — строка "Banner".
type BannerAuthor struct {
	ID          int32   `json:"id"`
	FullName    string  `json:"fullName"`
	Email       string  `json:"email,omitempty"`
	PhoneNumber *string `json:"phoneNumber,omitempty"`
	Photo       *string `json:"photo,omitempty"`
}

type BannerRow struct {
	ID            int32         `json:"id"`
	Name          string        `json:"name"`
	PhotoURL      string        `json:"photoUrl"`
	Place         string        `json:"place"`
	ModerateState string        `json:"moderateState,omitempty"`
	NavigateToURL string        `json:"navigateToUrl"`
	UserID        int32         `json:"userId"`
	Days          *int32        `json:"days,omitempty"`
	ExpiresAt     *time.Time    `json:"expiresAt,omitempty"`
	CreatedAt     time.Time     `json:"createdAt"`
	UpdatedAt     time.Time     `json:"updatedAt"`
	User          *BannerAuthor `json:"user,omitempty"`
}

func (r *BannerPG) Insert(ctx context.Context, name, photoURL, place, moderate, navigate string, userID int32, days *int32) (*BannerRow, error) {
	var b BannerRow
	err := r.pool.QueryRow(ctx, `
		INSERT INTO "Banner" (name, "photoUrl", place, "moderateState", "navigateToUrl", "userId", days, "createdAt", "updatedAt")
		VALUES ($1, $2, $3::"BannerPlace", $4::"BannerModerate", $5, $6, $7, NOW(), NOW())
		RETURNING id, name, "photoUrl", place::text, "moderateState"::text, "navigateToUrl", "userId", days, "expiresAt", "createdAt", "updatedAt"`,
		name, photoURL, place, moderate, navigate, userID, days,
	).Scan(&b.ID, &b.Name, &b.PhotoURL, &b.Place, &b.ModerateState, &b.NavigateToURL, &b.UserID, &b.Days, &b.ExpiresAt, &b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (r *BannerPG) FindAllApproved(ctx context.Context) ([]BannerRow, error) {
	return r.queryBanners(ctx, `WHERE b."moderateState" = 'APPROVED'::"BannerModerate" AND (b."expiresAt" IS NULL OR b."expiresAt" > NOW()) ORDER BY b."createdAt" DESC`, nil)
}

func (r *BannerPG) FindByPlaceApproved(ctx context.Context, place string) ([]BannerRow, error) {
	return r.queryBanners(ctx, `WHERE b.place = $1::"BannerPlace" AND b."moderateState" = 'APPROVED'::"BannerModerate" AND (b."expiresAt" IS NULL OR b."expiresAt" > NOW()) ORDER BY b."createdAt" DESC`, []any{place})
}

func (r *BannerPG) queryBanners(ctx context.Context, where string, args []any) ([]BannerRow, error) {
	q := `
		SELECT b.id, b.name, b."photoUrl", b.place::text, b."moderateState"::text, b."navigateToUrl", b."userId", b."expiresAt", b."createdAt", b."updatedAt",
			u.id, COALESCE(u."fullName", ''), COALESCE(u.email, ''), u."phoneNumber", u.photo
		FROM "Banner" b
		LEFT JOIN "User" u ON u.id = b."userId" ` + where
	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBannerRows(rows)
}

func scanBannerRows(rows pgx.Rows) ([]BannerRow, error) {
	out := make([]BannerRow, 0)
	for rows.Next() {
		var b BannerRow
		var uID *int32
		var uName, uEmail string
		var uPhone, uPhoto *string
		if err := rows.Scan(
			&b.ID, &b.Name, &b.PhotoURL, &b.Place, &b.ModerateState, &b.NavigateToURL, &b.UserID, &b.ExpiresAt, &b.CreatedAt, &b.UpdatedAt,
			&uID, &uName, &uEmail, &uPhone, &uPhoto,
		); err != nil {
			return nil, err
		}
		if uID != nil {
			b.User = &BannerAuthor{
				ID:          *uID,
				FullName:    uName,
				Email:       uEmail,
				PhoneNumber: uPhone,
				Photo:       uPhoto,
			}
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *BannerPG) FindRandomApproved(ctx context.Context, limit int) ([]BannerRow, error) {
	if limit < 1 {
		limit = 5
	}
	rows, err := r.pool.Query(ctx, `
		SELECT b.id, b.name, b."photoUrl", b.place::text, b."moderateState"::text, b."navigateToUrl", b."userId", b."expiresAt", b."createdAt", b."updatedAt",
			u.id, COALESCE(u."fullName", ''), COALESCE(u.email, ''), u."phoneNumber", u.photo
		FROM "Banner" b
		LEFT JOIN "User" u ON u.id = b."userId"
		WHERE b."moderateState" = 'APPROVED'::"BannerModerate"
		  AND (b."expiresAt" IS NULL OR b."expiresAt" > NOW())
		ORDER BY RANDOM()
		LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBannerRows(rows)
}

func (r *BannerPG) GetByID(ctx context.Context, id int32) (*BannerRow, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT b.id, b.name, b."photoUrl", b.place::text, b."moderateState"::text, b."navigateToUrl", b."userId", b."expiresAt", b."createdAt", b."updatedAt",
			u.id, COALESCE(u."fullName", ''), COALESCE(u.email, ''), u."phoneNumber", u.photo
		FROM "Banner" b
		LEFT JOIN "User" u ON u.id = b."userId"
		WHERE b.id = $1`, id)
	var b BannerRow
	var uID *int32
	var uName, uEmail string
	var uPhone, uPhoto *string
	err := row.Scan(
		&b.ID, &b.Name, &b.PhotoURL, &b.Place, &b.ModerateState, &b.NavigateToURL, &b.UserID, &b.ExpiresAt, &b.CreatedAt, &b.UpdatedAt,
		&uID, &uName, &uEmail, &uPhone, &uPhoto,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrBannerNotFound
	}
	if err == nil && uID != nil {
		b.User = &BannerAuthor{
			ID:          *uID,
			FullName:    uName,
			Email:       uEmail,
			PhoneNumber: uPhone,
			Photo:       uPhoto,
		}
	}
	return &b, err
}

func (r *BannerPG) Update(ctx context.Context, id int32, photoURL *string, place, navigateToURL, name, moderateState *string) (*BannerRow, error) {
	sets := []string{`"updatedAt" = NOW()`}
	args := []any{id}
	n := 2
	if photoURL != nil {
		sets = append(sets, fmt.Sprintf(`"photoUrl" = $%d`, n))
		args = append(args, *photoURL)
		n++
	}
	if place != nil && *place != "" {
		sets = append(sets, fmt.Sprintf(`place = $%d::"BannerPlace"`, n))
		args = append(args, *place)
		n++
	}
	if navigateToURL != nil {
		sets = append(sets, fmt.Sprintf(`"navigateToUrl" = $%d`, n))
		args = append(args, *navigateToURL)
		n++
	}
	if name != nil && *name != "" {
		sets = append(sets, fmt.Sprintf(`name = $%d`, n))
		args = append(args, *name)
		n++
	}
	if moderateState != nil && *moderateState != "" {
		sets = append(sets, fmt.Sprintf(`"moderateState" = $%d::"BannerModerate"`, n))
		args = append(args, *moderateState)
		n++
	}
	if len(sets) == 1 {
		return r.GetByID(ctx, id)
	}
	q := fmt.Sprintf(`UPDATE "Banner" SET %s WHERE id = $1`, strings.Join(sets, ", "))
	cmd, err := r.pool.Exec(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	if cmd.RowsAffected() == 0 {
		return nil, ErrBannerNotFound
	}
	return r.GetByID(ctx, id)
}

func (r *BannerPG) Delete(ctx context.Context, id int32) error {
	cmd, err := r.pool.Exec(ctx, `DELETE FROM "Banner" WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrBannerNotFound
	}
	return nil
}

func (r *BannerPG) SetModerateState(ctx context.Context, id int32, state string) error {
	cmd, err := r.pool.Exec(ctx, `UPDATE "Banner" SET "moderateState" = $2::"BannerModerate", "updatedAt" = NOW() WHERE id = $1`, id, state)
	if err != nil {
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrBannerNotFound
	}
	return nil
}

type BannerInsufficientError struct {
	Required  float64
	Available float64
}

func (e *BannerInsufficientError) Error() string {
	return fmt.Sprintf("banner: insufficient funds: required %.0f, available %.0f", e.Required, e.Available)
}

type ApproveBannerResult struct {
	UserID          int32
	UserEmail       string
	BannerName      string
	Price           float64
	BalanceUsed     float64
	BonusUsed       float64
	AlreadyApproved bool
	AlreadyPaid     bool
}

func (r *BannerPG) ApproveAndDeduct(ctx context.Context, id int32, pricePerDay float64) (*ApproveBannerResult, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID int32
	var name, place, moderateState string
	var isPaid bool
	var days int32
	err = tx.QueryRow(ctx, `
		SELECT "userId", name, place::text, COALESCE("moderateState"::text, 'MODERATE'), COALESCE("isPaid", false), COALESCE(days, 30)
		FROM "Banner"
		WHERE id = $1 FOR UPDATE`, id,
	).Scan(&userID, &name, &place, &moderateState, &isPaid, &days)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrBannerNotFound
	}
	if err != nil {
		return nil, err
	}
	if days < 1 {
		days = 1
	}
	price := pricePerDay * float64(days)

	if moderateState == "APPROVED" {
		return &ApproveBannerResult{
			UserID:          userID,
			BannerName:      name,
			Price:           price,
			AlreadyApproved: true,
			AlreadyPaid:     true,
		}, nil
	}

	var email string
	_ = tx.QueryRow(ctx, `SELECT COALESCE(email, '') FROM "User" WHERE id = $1`, userID).Scan(&email)

	// Если баннер уже был оплачен ранее (например, повторная модерация после редактирования) — повторно деньги не списываем
	if isPaid {
		if _, err := tx.Exec(ctx, `UPDATE "Banner" SET "moderateState" = 'APPROVED'::"BannerModerate", "expiresAt" = COALESCE("expiresAt", NOW() + make_interval(days => $2)), "updatedAt" = NOW() WHERE id = $1`, id, days); err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		return &ApproveBannerResult{
			UserID:      userID,
			UserEmail:   email,
			BannerName:  name,
			Price:       0,
			AlreadyPaid: true,
		}, nil
	}

	var bal, bonus float64
	err = tx.QueryRow(ctx, `SELECT balance, "bonusBalance" FROM "User" WHERE id = $1 FOR UPDATE`, userID).Scan(&bal, &bonus)
	if err != nil {
		return nil, err
	}

	avail := bal + bonus
	if avail < price {
		return nil, &BannerInsufficientError{Required: price, Available: avail}
	}

	balanceUsed := bal
	if balanceUsed < 0 {
		balanceUsed = 0
	}
	if balanceUsed > price {
		balanceUsed = price
	}
	bonusUsed := price - balanceUsed

	newBal := bal - balanceUsed
	newBonus := bonus - bonusUsed

	if _, err := tx.Exec(ctx, `UPDATE "User" SET balance = $2, "bonusBalance" = $3, "updatedAt" = NOW() WHERE id = $1`, userID, newBal, newBonus); err != nil {
		return nil, err
	}

	if _, err := tx.Exec(ctx, `UPDATE "Banner" SET "moderateState" = 'APPROVED'::"BannerModerate", "isPaid" = true, "expiresAt" = NOW() + make_interval(days => $2), "updatedAt" = NOW() WHERE id = $1`, id, days); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	return &ApproveBannerResult{
		UserID:      userID,
		UserEmail:   email,
		BannerName:  name,
		Price:       price,
		BalanceUsed: balanceUsed,
		BonusUsed:   bonusUsed,
	}, nil
}

func (r *BannerPG) GetBannerOwnerInfo(ctx context.Context, id int32) (bannerName string, userID int32, email string, err error) {
	err = r.pool.QueryRow(ctx, `
		SELECT b.name, b."userId", u.email
		FROM "Banner" b
		JOIN "User" u ON u.id = b."userId"
		WHERE b.id = $1`, id).Scan(&bannerName, &userID, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, "", ErrBannerNotFound
	}
	return bannerName, userID, email, err
}

// BannerModerateRow — очередь модерации с автором.
type BannerModerateRow struct {
	ID            int32     `json:"id"`
	Name          string    `json:"name"`
	PhotoURL      string    `json:"photoUrl"`
	Place         string    `json:"place"`
	NavigateToURL string    `json:"navigateToUrl"`
	CreatedAt     time.Time `json:"createdAt"`
	User          struct {
		ID          int32   `json:"id"`
		FullName    string  `json:"fullName"`
		Email       string  `json:"email,omitempty"`
		PhoneNumber *string `json:"phoneNumber,omitempty"`
		Photo       *string `json:"photo,omitempty"`
	} `json:"user"`
}

func (r *BannerPG) ListModerateQueue(ctx context.Context) ([]BannerModerateRow, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT b.id, b.name, b."photoUrl", b.place::text, b."navigateToUrl", b."createdAt",
			u.id, COALESCE(u."fullName", ''), COALESCE(u.email, ''), u."phoneNumber", u.photo
		FROM "Banner" b
		JOIN "User" u ON u.id = b."userId"
		WHERE b."moderateState" = 'MODERATE'::"BannerModerate"
		ORDER BY b."createdAt" DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BannerModerateRow
	for rows.Next() {
		var row BannerModerateRow
		if err := rows.Scan(&row.ID, &row.Name, &row.PhotoURL, &row.Place, &row.NavigateToURL, &row.CreatedAt,
			&row.User.ID, &row.User.FullName, &row.User.Email, &row.User.PhoneNumber, &row.User.Photo); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

type BannerHistoryRow struct {
	ID            int32      `json:"id"`
	Name          string     `json:"name"`
	PhotoURL      string     `json:"photoUrl"`
	Place         string     `json:"place"`
	NavigateToURL string     `json:"navigateToUrl"`
	ModerateState string     `json:"moderateState"`
	ExpiresAt     *time.Time `json:"expiresAt,omitempty"`
	CreatedAt     time.Time  `json:"createdAt"`
	UpdatedAt     time.Time  `json:"updatedAt"`
	User          struct {
		ID          int32   `json:"id"`
		FullName    string  `json:"fullName"`
		Email       string  `json:"email,omitempty"`
		PhoneNumber *string `json:"phoneNumber,omitempty"`
		Photo       *string `json:"photo,omitempty"`
	} `json:"user"`
}

func (r *BannerPG) ListHistory(ctx context.Context, status string) ([]BannerHistoryRow, error) {
	where := ""
	var args []any
	st := strings.ToUpper(strings.TrimSpace(status))
	if st == "APPROVED" || st == "DENIDED" || st == "MODERATE" {
		where = `WHERE b."moderateState" = $1::"BannerModerate"`
		args = append(args, st)
	}
	q := `
		SELECT b.id, b.name, b."photoUrl", b.place::text, b."navigateToUrl", COALESCE(b."moderateState"::text, 'MODERATE'), b."expiresAt", b."createdAt", b."updatedAt",
			u.id, COALESCE(u."fullName", ''), COALESCE(u.email, ''), u."phoneNumber", u.photo
		FROM "Banner" b
		JOIN "User" u ON u.id = b."userId"
		` + where + `
		ORDER BY b."updatedAt" DESC, b."createdAt" DESC`
	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BannerHistoryRow, 0)
	for rows.Next() {
		var row BannerHistoryRow
		if err := rows.Scan(
			&row.ID, &row.Name, &row.PhotoURL, &row.Place, &row.NavigateToURL,
			&row.ModerateState, &row.ExpiresAt, &row.CreatedAt, &row.UpdatedAt,
			&row.User.ID, &row.User.FullName, &row.User.Email, &row.User.PhoneNumber, &row.User.Photo,
		); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// BannerViewRow — ответ registerView.
type BannerViewRow struct {
	ID        int32     `json:"id"`
	BannerID  int32     `json:"bannerId"`
	UserID    *int32    `json:"userId"`
	IPAddress *string   `json:"ipAddress"`
	ViewedAt  time.Time `json:"viewedAt"`
}

func (r *BannerPG) FindRecentView(ctx context.Context, bannerID int32, since time.Time, userID *int32, ip string) (*BannerViewRow, error) {
	var q strings.Builder
	args := []any{bannerID, since}
	q.WriteString(`SELECT id, "bannerId", "userId", "ipAddress", "viewedAt" FROM "BannerView" WHERE "bannerId" = $1 AND "viewedAt" >= $2`)
	n := 3
	if userID != nil {
		q.WriteString(fmt.Sprintf(` AND "userId" = $%d`, n))
		args = append(args, *userID)
	} else if strings.TrimSpace(ip) != "" {
		q.WriteString(fmt.Sprintf(` AND "userId" IS NULL AND "ipAddress" = $%d`, n))
		args = append(args, strings.TrimSpace(ip))
	}
	q.WriteString(` ORDER BY "viewedAt" DESC LIMIT 1`)
	row := r.pool.QueryRow(ctx, q.String(), args...)
	var v BannerViewRow
	err := row.Scan(&v.ID, &v.BannerID, &v.UserID, &v.IPAddress, &v.ViewedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (r *BannerPG) InsertView(ctx context.Context, bannerID int32, userID *int32, ip *string) (*BannerViewRow, error) {
	var v BannerViewRow
	err := r.pool.QueryRow(ctx, `
		INSERT INTO "BannerView" ("bannerId", "userId", "ipAddress", "viewedAt")
		VALUES ($1, $2, $3, NOW())
		RETURNING id, "bannerId", "userId", "ipAddress", "viewedAt"`,
		bannerID, userID, ip,
	).Scan(&v.ID, &v.BannerID, &v.UserID, &v.IPAddress, &v.ViewedAt)
	return &v, err
}

func (r *BannerPG) CountViews(ctx context.Context, bannerID int32) (int64, error) {
	var n int64
	err := r.pool.QueryRow(ctx, `SELECT COUNT(*)::bigint FROM "BannerView" WHERE "bannerId" = $1`, bannerID).Scan(&n)
	return n, err
}

func (r *BannerPG) CountDistinctViewUsers(ctx context.Context, bannerID int32) (int64, error) {
	var n int64
	err := r.pool.QueryRow(ctx, `SELECT COUNT(DISTINCT "userId")::bigint FROM "BannerView" WHERE "bannerId" = $1 AND "userId" IS NOT NULL`, bannerID).Scan(&n)
	return n, err
}

type BannerViewsByDay struct {
	Date  string `json:"date"`
	Views int64  `json:"views"`
}

func (r *BannerPG) ViewsByDay(ctx context.Context, bannerID int32, since time.Time) ([]BannerViewsByDay, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT ("viewedAt"::date)::text, COUNT(*)::bigint
		FROM "BannerView"
		WHERE "bannerId" = $1 AND "viewedAt" >= $2
		GROUP BY "viewedAt"::date
		ORDER BY ("viewedAt"::date) DESC`, bannerID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BannerViewsByDay
	for rows.Next() {
		var d BannerViewsByDay
		if err := rows.Scan(&d.Date, &d.Views); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// UserBannerStat — баннер пользователя со статистикой и статусом модерации.
type UserBannerStat struct {
	ID            int32      `json:"id"`
	Name          string     `json:"name"`
	Place         string     `json:"place"`
	PhotoURL      string     `json:"photoUrl"`
	NavigateToURL string     `json:"navigateToUrl"`
	ModerateState string     `json:"moderateState"`
	IsPaid        bool       `json:"isPaid"`
	ExpiresAt     *time.Time `json:"expiresAt,omitempty"`
	TotalViews    int64      `json:"totalViews"`
	CreatedAt     time.Time  `json:"createdAt"`
}

func (r *BannerPG) UserBannersStats(ctx context.Context, userID int32) ([]UserBannerStat, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT b.id, b.name, b.place::text, b."photoUrl", b."navigateToUrl", COALESCE(b."moderateState"::text, 'MODERATE'), COALESCE(b."isPaid", false), b."expiresAt", b."createdAt",
			(SELECT COUNT(*)::bigint FROM "BannerView" v WHERE v."bannerId" = b.id) AS vc
		FROM "Banner" b
		WHERE b."userId" = $1
		ORDER BY b."createdAt" DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserBannerStat
	for rows.Next() {
		var s UserBannerStat
		if err := rows.Scan(&s.ID, &s.Name, &s.Place, &s.PhotoURL, &s.NavigateToURL, &s.ModerateState, &s.IsPaid, &s.ExpiresAt, &s.CreatedAt, &s.TotalViews); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

type ExpiredBannerInfo struct {
	ID     int32
	Name   string
	UserID int32
}

// ExpireOutdatedBanners переводит просроченные одобренные баннеры в статус DENIDED и сбрасывает isPaid,
// чтобы при повторном размещении требовалась новая оплата.
func (r *BannerPG) ExpireOutdatedBanners(ctx context.Context) ([]ExpiredBannerInfo, error) {
	rows, err := r.pool.Query(ctx, `
		UPDATE "Banner"
		SET "moderateState" = 'DENIDED'::"BannerModerate", "isPaid" = false, "updatedAt" = NOW()
		WHERE "moderateState" = 'APPROVED'::"BannerModerate"
		  AND "expiresAt" IS NOT NULL
		  AND "expiresAt" <= NOW()
		RETURNING id, name, "userId"`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExpiredBannerInfo
	for rows.Next() {
		var item ExpiredBannerInfo
		if err := rows.Scan(&item.ID, &item.Name, &item.UserID); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

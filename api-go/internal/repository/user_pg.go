package repository

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"med-vito/api-go/internal/domain"
)

type UserPG struct {
	pool *pgxpool.Pool
}

func NewUserPG(pool *pgxpool.Pool) *UserPG {
	return &UserPG{pool: pool}
}

func (r *UserPG) FindUserByLogin(ctx context.Context, login string) (*domain.UserEntity, error) {
	const q = `
		SELECT u."id", u."fullName", u."email", u."phoneNumber", u."password", u."profileType"::text,
		       u."photo", u."rating", u."isAnswersCall", u."roleId", r."name",
		       u."isBanned", u."isEmailVerified", u."isPhoneVerified", u."isResetVerified",
		       u."balance", u."bonusBalance", COALESCE(u."isHidePhone", false)
		FROM "User" u
		LEFT JOIN "Role" r ON u."roleId" = r."id"
		WHERE u."email" = $1 OR u."phoneNumber" = $1
		LIMIT 1`
	return r.scanUser(ctx, r.pool.QueryRow(ctx, q, login))
}

func (r *UserPG) FindUserByEmailOrPhone(ctx context.Context, email, phone string) (bool, error) {
	const q = `SELECT 1 FROM "User" WHERE "email" = $1 OR "phoneNumber" = $2 LIMIT 1`
	var one int
	err := r.pool.QueryRow(ctx, q, email, phone).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (r *UserPG) FindUserByEmail(ctx context.Context, email string) (*domain.UserEntity, error) {
	const q = `
		SELECT u."id", u."fullName", u."email", u."phoneNumber", u."password", u."profileType"::text,
		       u."photo", u."rating", u."isAnswersCall", u."roleId", r."name",
		       u."isBanned", u."isEmailVerified", u."isPhoneVerified", u."isResetVerified",
		       u."balance", u."bonusBalance", COALESCE(u."isHidePhone", false)
		FROM "User" u
		LEFT JOIN "Role" r ON u."roleId" = r."id"
		WHERE u."email" = $1`
	return r.scanUser(ctx, r.pool.QueryRow(ctx, q, email))
}

func (r *UserPG) FindUserByPhone(ctx context.Context, phone string) (*domain.UserEntity, error) {
	const q = `
		SELECT u."id", u."fullName", u."email", u."phoneNumber", u."password", u."profileType"::text,
		       u."photo", u."rating", u."isAnswersCall", u."roleId", r."name",
		       u."isBanned", u."isEmailVerified", u."isPhoneVerified", u."isResetVerified",
		       u."balance", u."bonusBalance", COALESCE(u."isHidePhone", false)
		FROM "User" u
		LEFT JOIN "Role" r ON u."roleId" = r."id"
		WHERE u."phoneNumber" = $1 LIMIT 1`
	return r.scanUser(ctx, r.pool.QueryRow(ctx, q, phone))
}

func (r *UserPG) UpdatePhoneNumber(ctx context.Context, userID int32, phone string) error {
	_, err := r.pool.Exec(ctx, `UPDATE "User" SET "phoneNumber" = $2, "isPhoneVerified" = true, "updatedAt" = NOW() WHERE id = $1`, userID, phone)
	return err
}

func (r *UserPG) UpdateEmailAddress(ctx context.Context, userID int32, email string) error {
	_, err := r.pool.Exec(ctx, `UPDATE "User" SET "email" = $2, "isEmailVerified" = true, "updatedAt" = NOW() WHERE id = $1`, userID, email)
	return err
}

func (r *UserPG) FindUserByID(ctx context.Context, id int32) (*domain.UserEntity, error) {
	const q = `
		SELECT u."id", u."fullName", u."email", u."phoneNumber", u."password", u."profileType"::text,
		       u."photo", u."rating", u."isAnswersCall", u."roleId", r."name",
		       u."isBanned", u."isEmailVerified", u."isPhoneVerified", u."isResetVerified",
		       u."balance", u."bonusBalance", COALESCE(u."isHidePhone", false)
		FROM "User" u
		LEFT JOIN "Role" r ON u."roleId" = r."id"
		WHERE u."id" = $1`
	return r.scanUser(ctx, r.pool.QueryRow(ctx, q, id))
}

func (r *UserPG) scanUser(ctx context.Context, row pgx.Row) (*domain.UserEntity, error) {
	var u domain.UserEntity
	var roleName *string
	err := row.Scan(
		&u.ID, &u.FullName, &u.Email, &u.PhoneNumber, &u.PasswordHash, &u.ProfileType,
		&u.Photo, &u.Rating, &u.IsAnswersCall, &u.RoleID, &roleName,
		&u.IsBanned, &u.IsEmailVerified, &u.IsPhoneVerified, &u.IsResetVerified,
		&u.Balance, &u.BonusBalance, &u.IsHidePhone,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	u.RoleName = roleName
	return &u, nil
}

func (r *UserPG) RoleIDByName(ctx context.Context, name string) (int32, error) {
	const q = `SELECT "id" FROM "Role" WHERE "name" = $1`
	var id int32
	if err := r.pool.QueryRow(ctx, q, name).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	return id, nil
}

func (r *UserPG) UserIDExists(ctx context.Context, id int32) (bool, error) {
	const q = `SELECT 1 FROM "User" WHERE "id" = $1`
	var one int
	err := r.pool.QueryRow(ctx, q, id).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// GenerateUniqueUserID — 7-значный id как в Nest id-generator.
func (r *UserPG) GenerateUniqueUserID(ctx context.Context) (int32, error) {
	const minID, maxID = 1_000_000, 9_999_999
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	for attempt := 0; attempt < 100; attempt++ {
		id := int32(minID + rng.Intn(maxID-minID+1))
		ok, err := r.UserIDExists(ctx, id)
		if err != nil {
			return 0, err
		}
		if !ok {
			return id, nil
		}
	}
	return 0, fmt.Errorf("не удалось сгенерировать уникальный user id")
}

func (r *UserPG) InsertUser(ctx context.Context, id int32, fullName, email, phone, passwordHash string, roleID int32) error {
	const q = `
		INSERT INTO "User" ("id","fullName","email","phoneNumber","password","roleId","updatedAt")
		VALUES ($1,$2,$3,$4,$5,$6,NOW())`
	_, err := r.pool.Exec(ctx, q, id, fullName, email, phone, passwordHash, roleID)
	return err
}

func (r *UserPG) SetResetVerified(ctx context.Context, userID int32, v bool) error {
	tag, err := r.pool.Exec(ctx, `UPDATE "User" SET "isResetVerified" = $2, "updatedAt" = NOW() WHERE "id" = $1`, userID, v)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *UserPG) UpdatePassword(ctx context.Context, userID int32, passwordHash string) error {
	const q = `UPDATE "User" SET "password" = $2, "isResetVerified" = false, "updatedAt" = NOW() WHERE "id" = $1`
	tag, err := r.pool.Exec(ctx, q, userID, passwordHash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UserAdminRow — список пользователей для админки (как findAll в Nest).
type UserAdminRow struct {
	ID               int32
	CreatedAt        time.Time
	IsBanned         bool
	FullName         string
	Email            string
	PhoneNumber      string
	Rating           *int32
	ProfileType      string
	Photo            *string
	Balance          float64
	BonusBalance     float64
	RoleName         *string
	IsEmailVerified  bool
	IsPhoneVerified  bool
	ProductsCount    int32
	DraftsCount      int32
	ModerationCount  int32
	ActiveCount      int32
	HiddenCount      int32
	DeniedCount      int32
	PaidCount        int32
	FreeCount        int32
	UsedFreeAds      int32
	FreeAdsLimit     int32
	ReviewsCount     int32
}

func (r *UserPG) ListUsersAdmin(ctx context.Context) ([]UserAdminRow, error) {
	const q = `
		SELECT u."id", u."createdAt", u."isBanned", u."fullName", u."email", u."phoneNumber", u."rating",
		       u."profileType"::text, u."photo", u."balance", u."bonusBalance",
		       r."name",
		       COALESCE(u."isEmailVerified", false),
		       COALESCE(u."isPhoneVerified", true),
		       COUNT(p."id")::int,
		       COUNT(p."id") FILTER (WHERE p."moderateState" = 'DRAFT'::"ProductModerate")::int,
		       COUNT(p."id") FILTER (WHERE p."moderateState" IN ('MODERATE'::"ProductModerate", 'AI_REVIEWED'::"ProductModerate"))::int,
		       COUNT(p."id") FILTER (WHERE p."moderateState" = 'APPROVED'::"ProductModerate" AND NOT p."isHide")::int,
		       COUNT(p."id") FILTER (WHERE p."moderateState" = 'APPROVED'::"ProductModerate" AND p."isHide")::int,
		       COUNT(p."id") FILTER (WHERE p."moderateState" = 'DENIDED'::"ProductModerate")::int,
		       (SELECT COUNT(DISTINCT pp."productId") FROM "ProductPromotion" pp JOIN "Product" pr ON pr.id = pp."productId" WHERE pr."userId" = u."id" AND pp."isActive" = true AND pp."isPaid" = true AND pp."endDate" >= NOW())::int,
		       GREATEST(0, COUNT(p."id") FILTER (WHERE p."moderateState" = 'APPROVED'::"ProductModerate" AND NOT p."isHide")::int - (SELECT COUNT(DISTINCT pp."productId") FROM "ProductPromotion" pp JOIN "Product" pr ON pr.id = pp."productId" WHERE pr."userId" = u."id" AND pp."isActive" = true AND pp."isPaid" = true AND pp."endDate" >= NOW())::int),
		       CASE
		         WHEN DATE_TRUNC('month', COALESCE(u."lastAdLimitReset", NOW()) AT TIME ZONE 'UTC') = DATE_TRUNC('month', NOW() AT TIME ZONE 'UTC')
		         THEN COALESCE(u."usedFreeAds", 0)
		         ELSE 0
		       END,
		       COALESCE(u."freeAdsLimit", 6),
		       COALESCE((SELECT COUNT(*)::int FROM "Review" rev WHERE rev."reviewedUserId" = u."id"), 0)::int
		FROM "User" u
		LEFT JOIN "Role" r ON r."id" = u."roleId"
		LEFT JOIN "Product" p ON p."userId" = u."id"
		WHERE COALESCE(u.email, '') NOT LIKE 'guest\_%@guest.local' ESCAPE '\'
		  AND COALESCE(u."phoneNumber", '') NOT LIKE 'GUEST\_%' ESCAPE '\'
		GROUP BY u."id", u."createdAt", r."name"`
	rows, err := r.pool.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserAdminRow
	for rows.Next() {
		var row UserAdminRow
		if err := rows.Scan(&row.ID, &row.CreatedAt, &row.IsBanned, &row.FullName, &row.Email, &row.PhoneNumber,
			&row.Rating, &row.ProfileType, &row.Photo, &row.Balance, &row.BonusBalance,
			&row.RoleName, &row.IsEmailVerified, &row.IsPhoneVerified,
			&row.ProductsCount, &row.DraftsCount, &row.ModerationCount, &row.ActiveCount,
			&row.HiddenCount, &row.DeniedCount, &row.PaidCount, &row.FreeCount, &row.UsedFreeAds, &row.FreeAdsLimit,
			&row.ReviewsCount); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (r *UserPG) GetBannedState(ctx context.Context, id int32) (bool, error) {
	var b bool
	err := r.pool.QueryRow(ctx, `SELECT "isBanned" FROM "User" WHERE "id" = $1`, id).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	return b, err
}

func (r *UserPG) SetBanned(ctx context.Context, id int32, banned bool) error {
	tag, err := r.pool.Exec(ctx, `UPDATE "User" SET "isBanned" = $2, "updatedAt" = NOW() WHERE "id" = $1`, id, banned)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *UserPG) DeleteUserByID(ctx context.Context, id int32) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM "User" WHERE "id" = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UserInfoRow — поля для публичной карточки / сброса лимита.
type UserInfoRow struct {
	ID               int32
	FullName         string
	ProfileType      string
	PhoneNumber      string
	IsHidePhone      bool
	Balance          float64
	BonusBalance     float64
	Photo            *string
	FreeAdsLimit     int32
	UsedFreeAds      int32
	LastAdLimitReset time.Time
}

func (r *UserPG) GetUserInfoRow(ctx context.Context, id int32) (*UserInfoRow, error) {
	const q = `
		SELECT u."id", u."fullName", u."profileType"::text, u."phoneNumber", COALESCE(u."isHidePhone", false), u."balance", u."bonusBalance",
		       u."photo", u."freeAdsLimit", u."usedFreeAds", u."lastAdLimitReset"
		FROM "User" u WHERE u."id" = $1`
	var row UserInfoRow
	err := r.pool.QueryRow(ctx, q, id).Scan(
		&row.ID, &row.FullName, &row.ProfileType, &row.PhoneNumber, &row.IsHidePhone, &row.Balance, &row.BonusBalance,
		&row.Photo, &row.FreeAdsLimit, &row.UsedFreeAds, &row.LastAdLimitReset,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *UserPG) ResetMonthlyFreeAds(ctx context.Context, userID int32, now time.Time) error {
	_, err := r.pool.Exec(ctx,
		`UPDATE "User" SET "usedFreeAds" = 0, "lastAdLimitReset" = $2, "updatedAt" = NOW() WHERE "id" = $1`,
		userID, now)
	return err
}

func (r *UserPG) ApprovedReviewsStats(ctx context.Context, reviewedUserID int32) (avg float64, count int32, err error) {
	const q = `
		SELECT COALESCE(AVG("rating"), 0)::float8, COUNT(*)::int
		FROM "Review"
		WHERE "reviewedUserId" = $1 AND "moderateState"::text = 'APPROVED'`
	err = r.pool.QueryRow(ctx, q, reviewedUserID).Scan(&avg, &count)
	return avg, count, err
}

// FreeAdsState — для remaining-free-ads.
type FreeAdsState struct {
	FreeAdsLimit     int32
	UsedFreeAds      int32
	LastAdLimitReset time.Time
}

func (r *UserPG) GetFreeAdsState(ctx context.Context, userID int32) (*FreeAdsState, error) {
	const q = `SELECT "freeAdsLimit", "usedFreeAds", "lastAdLimitReset" FROM "User" WHERE "id" = $1`
	var s FreeAdsState
	err := r.pool.QueryRow(ctx, q, userID).Scan(&s.FreeAdsLimit, &s.UsedFreeAds, &s.LastAdLimitReset)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (r *UserPG) GetPhoneForUser(ctx context.Context, userID int32) (string, error) {
	var p string
	err := r.pool.QueryRow(ctx, `SELECT "phoneNumber" FROM "User" WHERE "id" = $1`, userID).Scan(&p)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return p, err
}

func (r *UserPG) PhoneViewExists(ctx context.Context, viewedByID, viewedUserID int32) (bool, error) {
	const q = `SELECT 1 FROM "PhoneNumberView" WHERE "viewedById" = $1 AND "viewedUserId" = $2 LIMIT 1`
	var one int
	err := r.pool.QueryRow(ctx, q, viewedByID, viewedUserID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (r *UserPG) InsertPhoneView(ctx context.Context, viewedByID, viewedUserID int32) error {
	_, err := r.pool.Exec(ctx,
		`INSERT INTO "PhoneNumberView" ("viewedById", "viewedUserId") VALUES ($1, $2)
		 ON CONFLICT ("viewedById", "viewedUserId") DO NOTHING`,
		viewedByID, viewedUserID)
	return err
}

func (r *UserPG) GetUserPhoto(ctx context.Context, userID int32) (*string, error) {
	var ph *string
	err := r.pool.QueryRow(ctx, `SELECT "photo" FROM "User" WHERE "id" = $1`, userID).Scan(&ph)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return ph, err
}

func (r *UserPG) GetPhoneAndHideForUser(ctx context.Context, userID int32) (string, bool, error) {
	var ph string
	var hide bool
	err := r.pool.QueryRow(ctx, `SELECT "phoneNumber", COALESCE("isHidePhone", false) FROM "User" WHERE id = $1`, userID).Scan(&ph, &hide)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, ErrNotFound
	}
	return ph, hide, err
}

// UserSettingsPatch — PATCH настроек (только заданные поля).
type UserSettingsPatch struct {
	FullName      *string
	PhoneNumber   *string
	IsAnswersCall *bool
	IsHidePhone   *bool
	ProfileType   *string
	Photo         *string
	Email         *string
}

func (r *UserPG) UpdateUserSettings(ctx context.Context, userID int32, p UserSettingsPatch) error {
	// Собираем SET динамически — как spread dto в Prisma.
	var sets []string
	var args []any
	n := 1
	if p.FullName != nil {
		sets = append(sets, fmt.Sprintf(`"fullName" = $%d`, n))
		args = append(args, *p.FullName)
		n++
	}
	if p.PhoneNumber != nil {
		sets = append(sets, fmt.Sprintf(`"phoneNumber" = $%d`, n))
		args = append(args, *p.PhoneNumber)
		n++
	}
	if p.Email != nil {
		sets = append(sets, fmt.Sprintf(`"email" = $%d`, n))
		args = append(args, *p.Email)
		n++
	}
	if p.IsAnswersCall != nil {
		sets = append(sets, fmt.Sprintf(`"isAnswersCall" = $%d`, n))
		args = append(args, *p.IsAnswersCall)
		n++
	}
	if p.IsHidePhone != nil {
		sets = append(sets, fmt.Sprintf(`"isHidePhone" = $%d`, n))
		args = append(args, *p.IsHidePhone)
		n++
	}
	if p.ProfileType != nil {
		sets = append(sets, fmt.Sprintf(`"profileType" = $%d::"ProfileType"`, n))
		args = append(args, *p.ProfileType)
		n++
	}
	if p.Photo != nil {
		sets = append(sets, fmt.Sprintf(`"photo" = $%d`, n))
		args = append(args, *p.Photo)
		n++
	}
	if len(sets) == 0 {
		return nil
	}
	sets = append(sets, `"updatedAt" = NOW()`)
	args = append(args, userID)
	q := fmt.Sprintf(`UPDATE "User" SET %s WHERE "id" = $%d`, strings.Join(sets, ", "), n)
	tag, err := r.pool.Exec(ctx, q, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *UserPG) SetEmailVerified(ctx context.Context, userID int32, v bool) error {
	tag, err := r.pool.Exec(ctx, `UPDATE "User" SET "isEmailVerified" = $2, "updatedAt" = NOW() WHERE "id" = $1`, userID, v)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *UserPG) SetEmail(ctx context.Context, userID int32, email string) error {
	tag, err := r.pool.Exec(ctx, `UPDATE "User" SET "email" = $2, "updatedAt" = NOW() WHERE "id" = $1`, userID, email)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *UserPG) SetPhone(ctx context.Context, userID int32, phone string) error {
	tag, err := r.pool.Exec(ctx, `UPDATE "User" SET "phoneNumber" = $2, "updatedAt" = NOW() WHERE "id" = $1`, userID, phone)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *UserPG) SetPhoneVerified(ctx context.Context, userID int32, v bool) error {
	tag, err := r.pool.Exec(ctx, `UPDATE "User" SET "isPhoneVerified" = $2, "updatedAt" = NOW() WHERE "id" = $1`, userID, v)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *UserPG) SetBonusBalance(ctx context.Context, userID int32, v float64) error {
	tag, err := r.pool.Exec(ctx, `UPDATE "User" SET "bonusBalance" = $2, "updatedAt" = NOW() WHERE "id" = $1`, userID, v)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AdminUserPatch — админское обновление пользователя.
type AdminUserPatch struct {
	FullName     *string
	Email        *string
	PhoneNumber  *string
	ProfileType  *string
	BonusBalance *float64
}

func (r *UserPG) FindUserIDByEmail(ctx context.Context, email string) (*int32, error) {
	var id int32
	err := r.pool.QueryRow(ctx, `SELECT "id" FROM "User" WHERE "email" = $1`, email).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func (r *UserPG) FindUserIDByPhone(ctx context.Context, phone string) (*int32, error) {
	var id int32
	err := r.pool.QueryRow(ctx, `SELECT "id" FROM "User" WHERE "phoneNumber" = $1`, phone).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// FindOAuthUserIDByProviderExternalID находит пользователя, созданного через OAuth-провайдера,
// по стабильному externalID (в наших плейсхолдерах email/phone).
func (r *UserPG) FindOAuthUserIDByProviderExternalID(ctx context.Context, provider, externalID string) (*int32, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	externalID = strings.TrimSpace(externalID)
	if provider == "" || externalID == "" {
		return nil, nil
	}

	if id, err := r.FindOAuthIdentityUserID(ctx, provider, externalID); err != nil {
		return nil, err
	} else if id != nil {
		return id, nil
	}

	baseEmail := provider + "_" + externalID + "@oauth.local"
	basePhone := strings.ToUpper(provider) + "_" + externalID
	emailLike := provider + "_" + externalID + "\\_%@oauth.local"
	phoneLike := strings.ToUpper(provider) + "_" + externalID + "\\_%"

	const q = `
		SELECT "id"
		FROM "User"
		WHERE "email" = $1
		   OR "phoneNumber" = $2
		   OR "email" LIKE $3 ESCAPE '\'
		   OR "phoneNumber" LIKE $4 ESCAPE '\'
		ORDER BY "createdAt" DESC
		LIMIT 1`

	var id int32
	err := r.pool.QueryRow(ctx, q, baseEmail, basePhone, emailLike, phoneLike).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func (r *UserPG) FindOAuthIdentityUserID(ctx context.Context, provider, externalID string) (*int32, error) {
	var id int32
	err := r.pool.QueryRow(ctx, `SELECT "userId" FROM "OAuthIdentity" WHERE "provider" = $1 AND "externalId" = $2`, provider, externalID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func (r *UserPG) UpsertOAuthIdentity(ctx context.Context, provider, externalID string, userID int32) error {
	_, err := r.pool.Exec(ctx, `
		INSERT INTO "OAuthIdentity" ("provider", "externalId", "userId", "createdAt", "updatedAt")
		VALUES ($1, $2, $3, NOW(), NOW())
		ON CONFLICT ("provider", "externalId")
		DO UPDATE SET "userId" = EXCLUDED."userId", "updatedAt" = NOW()
	`, provider, externalID, userID)
	return err
}

func (r *UserPG) HasOAuthProviderForUser(ctx context.Context, userID int32, provider string) (bool, error) {
	var one int
	err := r.pool.QueryRow(ctx, `
		SELECT 1
		FROM "OAuthIdentity"
		WHERE "userId" = $1 AND "provider" = $2
		LIMIT 1
	`, userID, strings.ToLower(strings.TrimSpace(provider))).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (r *UserPG) GetUserEmailPhone(ctx context.Context, userID int32) (email, phone string, err error) {
	err = r.pool.QueryRow(ctx, `SELECT "email", "phoneNumber" FROM "User" WHERE "id" = $1`, userID).Scan(&email, &phone)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return email, phone, err
}

func (r *UserPG) UpdateUserAdmin(ctx context.Context, userID int32, p AdminUserPatch) error {
	var sets []string
	var args []any
	n := 1
	if p.FullName != nil {
		sets = append(sets, fmt.Sprintf(`"fullName" = $%d`, n))
		args = append(args, *p.FullName)
		n++
	}
	if p.Email != nil {
		sets = append(sets, fmt.Sprintf(`"email" = $%d`, n))
		args = append(args, *p.Email)
		n++
	}
	if p.PhoneNumber != nil {
		sets = append(sets, fmt.Sprintf(`"phoneNumber" = $%d`, n))
		args = append(args, *p.PhoneNumber)
		n++
	}
	if p.ProfileType != nil {
		sets = append(sets, fmt.Sprintf(`"profileType" = $%d::"ProfileType"`, n))
		args = append(args, *p.ProfileType)
		n++
	}
	if p.BonusBalance != nil {
		sets = append(sets, fmt.Sprintf(`"bonusBalance" = $%d`, n))
		args = append(args, *p.BonusBalance)
		n++
	}
	if len(sets) == 0 {
		return nil
	}
	sets = append(sets, `"updatedAt" = NOW()`)
	args = append(args, userID)
	q := fmt.Sprintf(`UPDATE "User" SET %s WHERE "id" = $%d`, strings.Join(sets, ", "), n)
	tag, err := r.pool.Exec(ctx, q, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *UserPG) SetUserRoleByName(ctx context.Context, userID int32, roleName string) error {
	var roleID int32
	if err := r.pool.QueryRow(ctx, `SELECT id FROM "Role" WHERE name = $1`, roleName).Scan(&roleID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	tag, err := r.pool.Exec(ctx, `UPDATE "User" SET "roleId" = $2, "updatedAt" = NOW() WHERE id = $1`, userID, roleID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

type UserSessionRow struct {
	SID                 string
	UserID              int32
	AuthProvider        string
	RequireVKOnboarding bool
	ExpiresAt           time.Time
}

func (r *UserPG) SaveUserSession(ctx context.Context, row UserSessionRow) error {
	const q = `
		INSERT INTO "UserSession" ("sid", "userId", "authProvider", "requireVkOnboarding", "expiresAt", "createdAt", "updatedAt")
		VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
		ON CONFLICT ("sid") DO UPDATE SET
			"userId" = EXCLUDED."userId",
			"authProvider" = EXCLUDED."authProvider",
			"requireVkOnboarding" = EXCLUDED."requireVkOnboarding",
			"expiresAt" = EXCLUDED."expiresAt",
			"updatedAt" = NOW()`
	_, err := r.pool.Exec(ctx, q, row.SID, row.UserID, row.AuthProvider, row.RequireVKOnboarding, row.ExpiresAt)
	return err
}

func (r *UserPG) FindUserSession(ctx context.Context, sid string) (*UserSessionRow, error) {
	const q = `
		SELECT "sid", "userId", "authProvider", "requireVkOnboarding", "expiresAt"
		FROM "UserSession"
		WHERE "sid" = $1 AND "expiresAt" > NOW()`
	var row UserSessionRow
	err := r.pool.QueryRow(ctx, q, sid).Scan(&row.SID, &row.UserID, &row.AuthProvider, &row.RequireVKOnboarding, &row.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *UserPG) TouchUserSession(ctx context.Context, sid string, expiresAt time.Time) error {
	_, err := r.pool.Exec(ctx, `UPDATE "UserSession" SET "expiresAt" = $2, "updatedAt" = NOW() WHERE "sid" = $1`, sid, expiresAt)
	return err
}

func (r *UserPG) DeleteUserSession(ctx context.Context, sid string) error {
	_, err := r.pool.Exec(ctx, `DELETE FROM "UserSession" WHERE "sid" = $1`, sid)
	return err
}

func (r *UserPG) DeleteUserSessionsByUserID(ctx context.Context, userID int32) error {
	_, err := r.pool.Exec(ctx, `DELETE FROM "UserSession" WHERE "userId" = $1`, userID)
	return err
}

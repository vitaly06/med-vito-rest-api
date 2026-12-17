package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ExtendWindowDays — за сколько дней до окончания срока можно продлить активное объявление.
const ExtendWindowDays = 7

var ErrExtendNotAllowed = errors.New("extend not allowed")

// ExtendProductTx продлевает АКТИВНОЕ (не скрытое, одобренное) объявление ещё на 30 дней
// от текущей даты окончания. Доступно за ExtendWindowDays дней до окончания срока.
// Тарификация та же, что и при возврате истёкшего объявления: бесплатный слот месяца или AdListingCost.
func (r *ProductPG) ExtendProductTx(ctx context.Context, productID, userID int32) (*ToggleProductResult, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var ownerID int32
	var isHide bool
	var moderate string
	var expiresAt *time.Time
	var createdAt time.Time
	err = tx.QueryRow(ctx, `
		SELECT "userId", "isHide", "moderateState"::text, "expiresAt", "createdAt"
		FROM "Product" WHERE id = $1 FOR UPDATE`, productID).Scan(&ownerID, &isHide, &moderate, &expiresAt, &createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if ownerID != userID {
		return nil, ErrForbidden
	}
	if isHide || moderate != "APPROVED" {
		return nil, ErrExtendNotAllowed
	}

	now := time.Now().UTC()
	base := createdAt.Add(30 * 24 * time.Hour)
	if expiresAt != nil && !expiresAt.IsZero() {
		base = *expiresAt
	}
	if base.Sub(now) > ExtendWindowDays*24*time.Hour {
		return nil, ErrExtendNotAllowed
	}
	if base.Before(now) {
		base = now
	}

	var freeLimit, usedAds int32
	var lastReset time.Time
	var balance, bonus float64
	err = tx.QueryRow(ctx, `
		SELECT "freeAdsLimit", "usedFreeAds", "lastAdLimitReset", "balance", "bonusBalance"
		FROM "User" WHERE id = $1 FOR UPDATE`, userID).Scan(&freeLimit, &usedAds, &lastReset, &balance, &bonus)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	lr := lastReset.UTC()
	if now.Month() != lr.Month() || now.Year() != lr.Year() {
		usedAds = 0
		if _, err = tx.Exec(ctx, `UPDATE "User" SET "usedFreeAds" = 0, "lastAdLimitReset" = $2, "updatedAt" = NOW() WHERE id = $1`, userID, now); err != nil {
			return nil, err
		}
	}
	freeLimit = FreeAdsMonthlyLimit

	wasPaid := false
	var bonusDeduct, balDeduct float64
	if usedAds >= freeLimit {
		if balance+bonus < float64(AdListingCost) {
			return nil, ErrInsufficientFunds
		}
		rem := float64(AdListingCost)
		bonusDeduct = bonus
		if bonusDeduct > rem {
			bonusDeduct = rem
		}
		rem -= bonusDeduct
		balDeduct = rem
		if _, err = tx.Exec(ctx, `UPDATE "User" SET "bonusBalance" = "bonusBalance" - $2, "balance" = "balance" - $3, "updatedAt" = NOW() WHERE id = $1`, userID, bonusDeduct, balDeduct); err != nil {
			return nil, err
		}
		wasPaid = true
	} else if _, err = tx.Exec(ctx, `UPDATE "User" SET "usedFreeAds" = "usedFreeAds" + 1, "updatedAt" = NOW() WHERE id = $1`, userID); err != nil {
		return nil, err
	}

	newExpires := base.Add(30 * 24 * time.Hour)
	if _, err = tx.Exec(ctx, `UPDATE "Product" SET "expiresAt" = $2, "updatedAt" = NOW() WHERE id = $1`, productID, newExpires); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}

	msg := "Объявление продлено на 30 дней"
	if wasPaid {
		msg = fmt.Sprintf("Объявление продлено на 30 дней. Списано %d ₽.", AdListingCost)
	} else {
		remaining := freeLimit - (usedAds + 1)
		if remaining < 0 {
			remaining = 0
		}
		msg = fmt.Sprintf("Объявление продлено на 30 дней. Использовано бесплатное объявление (осталось: %d).", remaining)
	}
	return &ToggleProductResult{
		IsHide:          false,
		Renewed:         true,
		Paid:            wasPaid,
		Cost:            AdListingCost,
		BonusDeducted:   bonusDeduct,
		BalanceDeducted: balDeduct,
		ExpiresAt:       &newExpires,
		Message:         msg,
	}, nil
}

// ClaimExpiringNotices атомарно помечает объявления, у которых осталось менее 3 дней, как «предупреждены»
// и возвращает только те, о которых ещё не уведомляли для текущего значения expiresAt.
// Благодаря этому каждое объявление попадает в уведомление ровно один раз за срок размещения.
func (r *ProductPG) ClaimExpiringNotices(ctx context.Context) ([]ExpiringProductRow, error) {
	rows, err := r.pool.Query(ctx, `
		UPDATE "Product" p
		SET "expiryNoticeFor" = COALESCE(p."expiresAt", p."createdAt" + INTERVAL '30 days')
		FROM "User" u
		WHERE u.id = p."userId"
		  AND p."moderateState"::text = 'APPROVED'
		  AND p."isHide" = false
		  AND COALESCE(p."expiresAt", p."createdAt" + INTERVAL '30 days') - INTERVAL '3 days' <= NOW()
		  AND COALESCE(p."expiresAt", p."createdAt" + INTERVAL '30 days') > NOW()
		  AND p."expiryNoticeFor" IS DISTINCT FROM COALESCE(p."expiresAt", p."createdAt" + INTERVAL '30 days')
		  AND p.id NOT IN (
		    SELECT "productId" FROM "ProductPromotion"
		    WHERE "isActive" = true AND "isPaid" = true AND "endDate" >= NOW()
		  )
		RETURNING p.id, p."userId", p.name, COALESCE(u.email, ''), COALESCE(u."phoneNumber", '')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExpiringProductRow
	for rows.Next() {
		var row ExpiringProductRow
		if err := rows.Scan(&row.ID, &row.UserID, &row.Name, &row.Email, &row.Phone); err != nil {
			continue
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

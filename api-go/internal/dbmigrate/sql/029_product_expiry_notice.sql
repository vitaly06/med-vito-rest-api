-- Для какого значения expiresAt уже отправлено предупреждение об окончании срока.
-- Меняется expiresAt (продление) -> предупреждение снова станет возможным.
ALTER TABLE "Product" ADD COLUMN IF NOT EXISTS "expiryNoticeFor" TIMESTAMPTZ;

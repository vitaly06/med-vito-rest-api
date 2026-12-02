ALTER TABLE "Banner"
  ADD COLUMN IF NOT EXISTS "expiresAt" TIMESTAMPTZ;

UPDATE "Banner"
SET "expiresAt" = COALESCE("updatedAt", "createdAt", NOW()) + INTERVAL '30 days'
WHERE "moderateState" = 'APPROVED'::"BannerModerate"
  AND "expiresAt" IS NULL;

ALTER TABLE "Product"
  ADD COLUMN IF NOT EXISTS "freeSlotCharged" BOOLEAN NOT NULL DEFAULT false;

UPDATE "Product"
SET "freeSlotCharged" = true
WHERE "moderateState" = 'APPROVED'::"ProductModerate";

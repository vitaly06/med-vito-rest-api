CREATE TABLE IF NOT EXISTS "UserSession" (
    "sid" text PRIMARY KEY,
    "userId" integer NOT NULL REFERENCES "User"("id") ON DELETE CASCADE,
    "authProvider" text NOT NULL DEFAULT 'password',
    "requireVkOnboarding" boolean NOT NULL DEFAULT false,
    "expiresAt" timestamp(3) with time zone NOT NULL,
    "createdAt" timestamp(3) with time zone NOT NULL DEFAULT NOW(),
    "updatedAt" timestamp(3) with time zone NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS "UserSession_userId_idx" ON "UserSession" ("userId");
CREATE INDEX IF NOT EXISTS "UserSession_expiresAt_idx" ON "UserSession" ("expiresAt");

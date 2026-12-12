-- What a run ran with and how full its session was (onboarding-console
-- R11, R12; verification/probes.md P54):
--   model, effort   the --model and --effort it ran with, NULL for the
--                   executor's default
--   route_reason    why that model: 自动选的原因 (at most 12 characters),
--                   「你指定的」 for /opus /sonnet /haiku, NULL otherwise
--   route_tier      the tier chosen (haiku, sonnet, opus), NULL without a
--                   choice; a task's tier only goes up
--   route_credits   what the automatic choice itself cost (in credits too)
--   context_pct     the session's context usage (0–100) at the run's end,
--                   Kiro's contextUsagePercentage; NULL when not reported
--   handoff         1 when the run began in a new session after a handoff
ALTER TABLE run ADD COLUMN model TEXT;
ALTER TABLE run ADD COLUMN effort TEXT;
ALTER TABLE run ADD COLUMN route_reason TEXT;
ALTER TABLE run ADD COLUMN route_tier TEXT CHECK (route_tier IN ('haiku', 'sonnet', 'opus'));
ALTER TABLE run ADD COLUMN route_credits REAL NOT NULL DEFAULT 0;
ALTER TABLE run ADD COLUMN context_pct REAL;
ALTER TABLE run ADD COLUMN handoff INTEGER NOT NULL DEFAULT 0 CHECK (handoff IN (0, 1));

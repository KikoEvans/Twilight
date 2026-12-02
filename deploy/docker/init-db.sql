-- ============================================================================
-- Twilight PostgreSQL Initialization
-- ============================================================================
-- This script runs automatically on first PostgreSQL container start.
--
-- IMPORTANT: Do NOT pre-create Twilight application tables or indexes here.
-- All tables (twilight_state, twilight_sessions, twilight_runtime_logs, etc.)
-- and migrations are owned and created automatically by the Go backend on
-- startup (internal/store/store_postgres.go). Pre-creating tables in this
-- script previously caused schema drift and startup failures (SQLSTATE 42703).
-- ============================================================================

-- Extension for UUID generation (optional)
CREATE EXTENSION IF NOT EXISTS "pgcrypto";

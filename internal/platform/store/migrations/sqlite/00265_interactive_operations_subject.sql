-- +goose Up
-- #5126: letting go of a reel first asks whether a person has asked to split it again, which finds
-- an operation by what it is about.
CREATE INDEX idx_interactive_operations_subject ON interactive_operations (kind, subject);

-- +goose Down
-- No down: forward-only (§16).
SELECT 1;

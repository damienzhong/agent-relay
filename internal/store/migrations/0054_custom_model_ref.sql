-- task.model_ref is the internal ID of the custom model a task runs on
-- (custommodel.Model.ID), fixed at intake from the line's profile: a line
-- switched to another model later leaves the task on its own, and a rename
-- only changes the name shown. '' for the CLIs.
--
-- run.input_tokens and run.output_tokens are a custom model run's tokens,
-- 0 for the CLIs (they report credits).
ALTER TABLE task ADD COLUMN model_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE run ADD COLUMN input_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE run ADD COLUMN output_tokens INTEGER NOT NULL DEFAULT 0;

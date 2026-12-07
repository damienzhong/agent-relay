-- The round's file list (task 23, design「工作区」文件清单): the file changes
-- the executor reported and Policy allowed in the round, as JSON
-- [{"path": <relative to the workspace>, "change": added|modified|deleted}].
-- Tasks work in the workspace itself, so the list is not computed from a
-- copy any more. The copy columns of task stay unused; no column is dropped.
ALTER TABLE round ADD COLUMN files TEXT NOT NULL DEFAULT '';

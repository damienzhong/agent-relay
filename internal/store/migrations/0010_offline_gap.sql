-- 恢复在线 is no longer a card of its own (2026-12-16, the owner: 「不用提醒，
-- 在发任务的时候，提醒离线就好了」): the background keeps the last offline
-- gap here, and the next task card the owner's message starts says it once.
--   offline_from  the last heartbeat before the gap (ms), NULL when none
--                 is waiting to be told
--   offline_to    the first heartbeat after it (ms)
ALTER TABLE ops_state ADD COLUMN offline_from INTEGER;
ALTER TABLE ops_state ADD COLUMN offline_to INTEGER;

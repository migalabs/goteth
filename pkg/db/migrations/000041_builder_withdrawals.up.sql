-- Gloas builder withdrawals, kept apart from t_withdrawals so that table holds
-- validator withdrawals only. A builder withdrawal is paid out of the builder
-- registry, mostly a bid payment to the proposer's fee recipient, and its
-- validator_index is the builder index with BUILDER_INDEX_FLAG (2^40) set.
-- The rows written to t_withdrawals before this migration are moved here.
CREATE TABLE IF NOT EXISTS t_builder_withdrawals(
	f_slot UInt64,
	f_index UInt64,
	f_builder_index UInt64,
	f_address TEXT,
	f_amount UInt64)
	ENGINE = ReplacingMergeTree()
	ORDER BY (f_index);

INSERT INTO t_builder_withdrawals (f_slot, f_index, f_builder_index, f_address, f_amount)
SELECT f_slot, f_index, bitAnd(f_val_idx, bitNot(toUInt64(1099511627776))), f_address, f_amount
FROM t_withdrawals
WHERE bitAnd(f_val_idx, toUInt64(1099511627776)) != 0;

DELETE FROM t_withdrawals WHERE bitAnd(f_val_idx, toUInt64(1099511627776)) != 0;

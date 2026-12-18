INSERT INTO t_withdrawals (f_slot, f_index, f_val_idx, f_address, f_amount)
SELECT f_slot, f_index, bitOr(f_builder_index, toUInt64(1099511627776)), f_address, f_amount
FROM t_builder_withdrawals;

DROP TABLE IF EXISTS t_builder_withdrawals;

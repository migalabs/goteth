-- Gloas (ePBS, EIP-7732) execution payload bids, one row per bid, from two
-- sources told apart by f_source.
--
--   gossip  every bid the beacon node accepts on the execution_payload_bid
--           event stream, winner or not. Live only, starting when goteth
--           enters head mode. Gossip forwards only the first bid of each
--           builder for a slot and parent, and only when it beats the best
--           bid already seen for them. It never carries a bid with a
--           non-zero execution_payment (a trusted bid), nor one for a
--           proposer whose preferences the node has not seen. So these rows
--           are at most one bid per builder, slot and parent, not every bid
--           a builder signed, and the winner can be missing.
--   block   the bid each proposed block committed to, read from the block:
--           the winner of its slot, always present for every Gloas block
--           goteth processes, self-builds included (builder index
--           18446744073709551615, value 0). f_arrival_timestamp_ms is 0.
--           Deleted and rewritten with the block on a reorg.
--
-- A winning bid that also came over gossip has one row of each source, so
-- grouping by (f_slot, f_builder_index, f_block_hash, f_value) gives each
-- bid once, with won = max(f_source = 'block').
--
--   f_arrival_timestamp_ms  local time goteth received the gossip event (ms)
--   f_value                 Gwei the builder commits to pay the proposer from
--                           the builder registry
--   f_execution_payment     Gwei paid to the proposer on the execution layer
--                           (trusted, so always 0 on gossip rows)
--   f_num_blobs             number of blob KZG commitments in the bid
--
-- The bid signature and prev_randao are not stored.
--
-- Same schema as the goteth v4 table of the same name, so both indexers can be
-- queried the same way.
--
-- Comments here must not carry semicolons: the migrate multi-statement
-- splitter cuts on them blindly.
CREATE TABLE IF NOT EXISTS t_execution_payload_bids (
	f_source                  LowCardinality(String) CODEC(ZSTD(3)),
	f_arrival_timestamp_ms    UInt64 CODEC(DoubleDelta, ZSTD(3)),
	f_slot                    UInt64 CODEC(DoubleDelta, ZSTD(3)),
	f_builder_index           UInt64 CODEC(T64, ZSTD(3)),
	f_value                   UInt64 CODEC(T64, ZSTD(3)),
	f_execution_payment       UInt64 CODEC(T64, ZSTD(3)),
	f_block_hash              String CODEC(ZSTD(3)),
	f_parent_block_hash       String CODEC(ZSTD(3)),
	f_parent_block_root       String CODEC(ZSTD(3)),
	f_fee_recipient           String CODEC(ZSTD(3)),
	f_gas_limit               UInt64 CODEC(T64, ZSTD(3)),
	f_num_blobs               UInt16 CODEC(T64, ZSTD(3)),
	f_execution_requests_root String CODEC(ZSTD(3))
	)
	ENGINE = ReplacingMergeTree()
	PARTITION BY intDiv(f_slot, 100000)
	ORDER BY (f_slot, f_source, f_builder_index, f_block_hash, f_value);

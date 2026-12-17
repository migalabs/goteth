-- Gloas (ePBS, EIP-7732) block columns on t_block_metrics.
--
--   f_payload_revealed   false when the builder withheld the execution payload
--                        envelope, so the slot has a beacon block but no EL block.
--                        Equal to f_proposed before Gloas, which is also the
--                        default existing rows read.
--   f_bid_builder_index  builder_index of the execution payload bid. The value
--                        18446744073709551615 is BUILDER_INDEX_SELF_BUILD (the
--                        proposer built its own payload) and is also what
--                        pre-Gloas rows read.
--   f_bid_value          value of the bid in Gwei that the builder commits to pay
--                        the proposer out of the builder registry. Committed, not
--                        necessarily paid: it settles only when the payload is
--                        applied or same-slot attesters reach the payment quorum,
--                        and a proposer slashing voids it. Zero for self-builds.
--   f_bid_execution_payment
--                        trusted payment in Gwei the builder makes to the proposer
--                        on the execution layer, outside the consensus layer.
--
-- Comments here must not carry semicolons: the migrate multi-statement
-- splitter cuts on them blindly.
ALTER TABLE t_block_metrics ADD COLUMN IF NOT EXISTS f_payload_revealed Bool DEFAULT f_proposed;
ALTER TABLE t_block_metrics ADD COLUMN IF NOT EXISTS f_bid_builder_index UInt64 DEFAULT 18446744073709551615;
ALTER TABLE t_block_metrics ADD COLUMN IF NOT EXISTS f_bid_value UInt64 DEFAULT 0 CODEC(T64, ZSTD(3));
ALTER TABLE t_block_metrics ADD COLUMN IF NOT EXISTS f_bid_execution_payment UInt64 DEFAULT 0 CODEC(T64, ZSTD(3));

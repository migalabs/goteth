# GotEth

GotEth is a go-written client that indexes all validator-related duties, parameters and transactions from Ethereum's consensus and execution layers.

The client indexes all the validator/epoch related metrics into a set of clickhouse tables which later on can be used to monitor the performance of validators in the beaconchain. See the [docs/tables.md](https://github.com/migalabs/goteth/blob/master/docs/tables.md) for more information on the tables indexed by Goteth.

This tool has been used to power the [migalabs.io](https://migalabs.io/) public dashboard.

## Prerequisites

To use the tool, the following requirements need to be installed in the machine:

- [go](https://go.dev/doc/install) 1.25 or above (as required by `go.mod`). Go also needs to be executable from the terminal.
- Clickhouse DB
- Access to an Ethereum consensus archival node (we have only tested using lighthouse in archival mode, other clients/configs might not work). IMPORTANT: Goteth requires the `/eth/v2/debug/beacon/states` endpoint enabled. To be able to fetch blob sidecars, the `--supernode` flag must be enabled in Lighthouse after Fulu hardfork.
- Access to an Ethereum execution node (optional)
- Access to a Clickhouse server database (use native port, usually 9000)

## Cloning

Goteth uses a fork of [github.com/attestantio/go-relay-client](https://github.com/attestantio/go-relay-client) as a git submodule. In order to be able to run goteth, you will need to clone the submodule as well with: `--recurse-submodules` flag.

```
git clone --recurse-submodules https://github.com/migalabs/goteth.git
```

## Installation

The repository provides a Makefile that will take care of all your problems.

To compile locally the client, just type the following command at the root of the directory:

```
make build
```

Or if you prefer to install the client locally type:

```
make install
```

## Metrics: database tables

- block: downloads withdrawals, blocks and block rewards
- epoch: download epoch metrics, proposer duties, validator last status,
- rewards: persists validator rewards metrics to database (activates epoch metrics)
- api_rewards: block rewards (consensus layer) are hard to calculate, but they can be downloaded from the Beacon API. However, keep in mind this takes a few seconds per block when not at the head (not recommended for backfilling). Without this, reward cannot be compared to max_reward when a validator is a proposer (32/1000k validators in an epoch). It depends on the Lighthouse API and we have registered some cases where the block reward was not returned.
- transactions: requests transaction receipts from the execution layer (`t_transactions`) and decodes the eth1 deposit logs from them (`t_eth1_deposits`). Requires `--el-endpoint` (activates block metrics)
- blob_sidecars: downloads the blob sidecars of every block from the consensus layer and stores their metadata in `t_blob_sidecars` (Deneb onwards, needs a supernode after the Fulu hardfork). `f_tx_hash` is only filled when `transactions` is also enabled (activates block metrics)

In `finalized` download mode, once following the chain head, goteth also records the p2p arrival of blob data in `t_data_column_sidecars_events`, one row per data column from the `data_column_sidecar` event stream. This does not depend on `--metrics`.

Go to [docs/tables.md](https://github.com/migalabs/goteth/blob/master/docs/tables.md) for more information on the tables indexed by Goteth.

### Gloas (ePBS)

From the Gloas fork (Glamsterdam, EIP-7732) the execution payload is revealed separately from the beacon block, and goteth adds two tables:

- `t_execution_payload_bids`: the bid each block committed to (`block` rows, with the `block` metric) and, in head mode, every bid gossiped on the `execution_payload_bid` event stream (`gossip` rows).
- `t_builder_withdrawals`: withdrawals paid out of the builder registry, mostly builders paying proposers the value of their bids. They are no longer written to `t_withdrawals`, which keeps only validator withdrawals (migration 41 moves the existing builder rows).

`t_block_metrics` also gains `f_payload_revealed` and the bid columns. See [docs/tables.md](https://github.com/migalabs/goteth/blob/master/docs/tables.md) for how payloads that the chain did not apply are handled.

### Table Sizes

Data from mainnet, May 2025.

- `t_validator_rewards_summary`: 1 month of data: `68GB`
- `t_validator_rewards_aggregations`: The size of `t_validator_rewards_summary` divided by `GOTETH_REWARDS_AGGREGATION_EPOCHS`. For example, if you set `GOTETH_REWARDS_AGGREGATION_EPOCHS=10`, the size of this table will be `6.8GB`.
- `t_transactions`: Since merge: `405GB`
- Rest of tables: `10GB`

Most tables in Goteth use the ClickHouse `ReplacingMergeTree` engine. For optimal operation, ClickHouse requires free disk space equal to the full size of each table to perform background optimizations and deletions. For example, if the rewards table occupies 68GB, you must have at least 68GB of free disk space available to safely delete rows (such as when using the validator window script). Insufficient free space may prevent these operations from completing successfully, further complicating the situation.

### Validator rewards aggregation

The tool can aggregate the rewards of the validators in the `t_validator_rewards_summary` table. This is done by aggregating the rewards of the last `GOTETH_REWARDS_AGGREGATION_EPOCHS` epochs. The aggregation is done by summing up the columns of each validator in the last `GOTETH_REWARDS_AGGREGATION_EPOCHS` epochs and storing the result in the `t_validator_rewards_aggregations` table.

It can be very useful when monitoring rewards over a long period of time, without having to worry about the size of the `t_validator_rewards_summary` table, if combined with the [`val-window` command](#validator-rewards-window). Please note that `GOTETH_REWARDS_AGGREGATION_EPOCHS` must be set to a value greater than 1 to be enabled and also be lower than `GOTETH_VAL_WINDOW_NUM_EPOCHS` to avoid data loss.

## Download mode

- Historical: this mode loops over slots between `initSlot` and `finalSlot`, which are configurable. Once all slots have been analyzed, the tool finishes the execution.
- Finalized: `initSlot` and `finalSlot` are ignored. The tool starts the historical mode from the database last slot to the current head (beacon node) and then follows the chain head. To do this, the tool subscribes to `head` events. See [here](https://ethereum.github.io/beacon-APIs/#/Events/eventstream) for more information.

## Running the tool

To execute the tool, first copy `.env-example` to `.env` and then edit it with your own configuration:

```
cp .env-example .env
```

_Running the tool (configurable in the `.env` file)_:

```
docker compose up goteth
```

_Available Commands_:

```
COMMANDS:
   blocks               analyze the Beacon Block of a given slot range
   val-window           Removes old rows from the validator rewards table according to given parameters
   pool-summary-refill  Recomputes t_pool_summary for an epoch range from the current rewards and pool tags
   help, h              Shows a list of commands or help for one command
```

_Available Options (configurable in the `.env` file)_

```

Blocks
OPTIONS:
   --bn-endpoint value     beacon node endpoint (to request the Beacon Blocks)
   --el-endpoint value     execution node endpoint (to request the Transaction Receipts, optional)
   --init-slot value       slot from where to start the backfill, historical mode (default: 0)
   --final-slot value      slot where to finish the backfill, historical mode (default: 0)
   --rewards-aggregation-epochs value  Number of epochs to aggregate rewards (default: 1 (no aggregation))
   --log-level value       log level: debug, warn, info, error
   --db-url value          example: clickhouse://beaconchain:beaconchain@localhost:9000/beacon_states?x-multi-statement=true
   --workers-num value     example: 3 (default: 4)
   --db-workers-num value  example: 3 (default: 4)
   --download-mode value   example: historical,finalized. Default: finalized
   --metrics value         example: epoch,block,rewards,transactions,api_rewards,blob_sidecars (default: epoch,block)
   --prometheus-port value Port on which to expose prometheus metrics (default: 9080)
   --max-request-retries value         Number of retries to make when a request fails. For head mode it shouldn't be higher than 3-4, for historical its recommended to be higher (default: 3)
   --beacon-contract-address value     Beacon contract address. Can be 'mainnet', 'holesky', 'sepolia' or directly the contract address in format '0x...' (default: mainnet)
   --help, -h              show help (default: false)
```

### Validator Rewards Window

The validator rewards table can get large in the database (see [Table Sizes](#table-sizes)), storing rewards for epochs which might not be relevant anymore to the user. We have developed a subcommand of the tool which maintains the last n epochs of rewards data in the database, pruning from the defined threshold backwards. So, one can configure the tool to maintain the last 100 epochs of data in the database, while pruning the rest.
The window only affects the `t_validator_rewards_summary` table. It follows the finalized checkpoints of the beacon node, so it needs `--bn-endpoint`.

Simply configure `GOTETH_VAL_WINDOW_NUM_EPOCHS` variable and run

```
docker compose up val-window
```

The compose service only sets `--num-epochs`; add any other option to its `command` if you need it.

```
Val-window
OPTIONS:
   --num-epochs value             number of epochs to keep in the database, from the database head backwards (default: 100)
   --delete-cadence-epochs value  run the retention DELETE only once every N epochs, to reduce ClickHouse mutation pressure on networks with many validators. 1 deletes on every finalized checkpoint (default: 32)
   --pool-reroll-epochs value     recompute t_pool_summary for the last N epochs whenever the validator to pool mapping in t_eth2_pubkeys changes, so late-tagged validators and pool renames reach recent history. 0 disables it (default: 0)
   --bn-endpoint value            beacon node endpoint (to follow the finalized checkpoints)
   --max-request-retries value    number of retries to make when a request fails (default: 3)
   --db-url value                 example: clickhouse://beaconchain:beaconchain@localhost:9000/beacon_states?x-multi-statement=true
   --log-level value              log level: debug, warn, info, error
```

### Pool summary refill

`pool-summary-refill` recomputes `t_pool_summary` for an epoch range from the rewards and pool tags currently in the database. It deletes the range first, so pool renames do not leave rows under the old name. Use it after re-tagging pools or backfilling rewards.

```
docker compose run --rm goteth pool-summary-refill --db-url=<db-url> --from-epoch=<first epoch> --to-epoch=<last epoch>
```

```
Pool-summary-refill
OPTIONS:
   --from-epoch value  first epoch of the range to recompute, inclusive (required)
   --to-epoch value    last epoch of the range to recompute, inclusive (required)
   --db-url value      example: clickhouse://beaconchain:beaconchain@localhost:9000/beacon_states?x-multi-statement=true
   --log-level value   log level: debug, warn, info, error
```

## Database migrations

The migrations live in `pkg/db/migrations` and goteth applies them on startup (the path is relative to the working directory, the Docker image already ships them there).

In case you encounter any issue with the database, you can force the database version using the golang-migrate command line. Please refer [here](https://github.com/golang-migrate/migrate) for more information.
More specifically, one could clean the migrations by forcing the version with <br>
`migrate -path pkg/db/migrations -database "clickhouse://host:port?username=user&password=password&database=clicks&x-multi-statement=true" force <current_version>` <br>
If specific upgrades or downgrades need to be done manually, one could do this with <br>
`migrate -path pkg/db/migrations -database "clickhouse://host:port?username=user&password=password&database=clicks&x-multi-statement=true" -verbose up`

# Migrating from `v2` to `v3` (Postgres to Clickhouse)

During `v3.0.0` we migrated our database system from PostgreSQL to Clickhouse.
If you wish to migrate your existing database, please follow [this](https://migalabs.notion.site/PostgreSQL-to-Clickhouse-migration-611a52a457824cd494d701773365f62f) guide.

# Citation

[![DOI](https://zenodo.org/badge/DOI/10.5281/zenodo.23567492.svg)](https://doi.org/10.5281/zenodo.23567492)

If you use GotEth in your work, please cite it using the metadata in [CITATION.cff](CITATION.cff), or the "Cite this repository" button on GitHub.

# Maintainers

@Zyra-V21

# Contributing

The project is open for everyone to contribute!

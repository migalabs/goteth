package spec

import (
	"encoding/binary"
	"fmt"
	"math/big"
	"time"

	"github.com/attestantio/go-eth2-client/spec"
	"github.com/attestantio/go-eth2-client/spec/altair"
	"github.com/attestantio/go-eth2-client/spec/bellatrix"
	"github.com/attestantio/go-eth2-client/spec/capella"
	"github.com/attestantio/go-eth2-client/spec/electra"
	"github.com/attestantio/go-eth2-client/spec/gloas"
	"github.com/attestantio/go-eth2-client/spec/phase0"
	"github.com/migalabs/goteth/pkg/utils"
	"github.com/sirupsen/logrus"
)

// This Wrapper is meant to include all common objects across Ethereum Hard Fork Specs
type AgnosticBlock struct {
	HardForkVersion       spec.DataVersion
	Slot                  phase0.Slot
	StateRoot             phase0.Root
	Root                  phase0.Root
	ParentRoot            phase0.Root
	ProposerIndex         phase0.ValidatorIndex
	Graffiti              [32]byte
	Proposed              bool
	Attestations          []*phase0.Attestation // For electra blocks, Attestations is nil
	VotesIncluded         uint64
	NewVotesIncluded      uint64
	Deposits              []*phase0.Deposit
	ProposerSlashings     []*phase0.ProposerSlashing
	AttesterSlashings     []*phase0.AttesterSlashing // For electra blocks, AttesterSlashings is nil
	VoluntaryExits        []*phase0.SignedVoluntaryExit
	SyncAggregate         *altair.SyncAggregate
	ExecutionPayload      AgnosticExecutionPayload
	BLSToExecutionChanges []*capella.SignedBLSToExecutionChange
	Reward                BlockRewards
	SSZsize               uint32
	SnappySize            uint32
	CompressionTime       time.Duration
	DecompressionTime     time.Duration
	ManualReward          phase0.Gwei
	// Electra
	ElectraAttestations      []*electra.Attestation
	ElectraAttesterSlashings []*electra.AttesterSlashing
	ExecutionRequests        *electra.ExecutionRequests
	// Gloas (ePBS): the block commits to a builder bid and the payload travels
	// in a separate envelope that may never be revealed. PayloadBid is nil
	// before Gloas; PayloadRevealed is only meaningful when PayloadBid is set.
	PayloadBid      *gloas.ExecutionPayloadBid
	PayloadRevealed bool
	// PayloadFetchFailed marks a Gloas block whose envelope could not be
	// fetched (not a 404): PayloadRevealed false then says nothing about the
	// payload. Not persisted.
	PayloadFetchFailed bool
}

// HasExecutionPayload reports whether ExecutionPayload holds a real payload:
// any proposed pre-Gloas block, or a Gloas block whose envelope was revealed.
func (b AgnosticBlock) HasExecutionPayload() bool {
	if !b.Proposed {
		return false
	}
	return b.PayloadBid == nil || b.PayloadRevealed
}

// ExecutionBlockHash is the EL block hash this block builds the chain to: the
// payload hash before Gloas, the committed bid hash from Gloas on (set even
// when the envelope is withheld).
func (b AgnosticBlock) ExecutionBlockHash() phase0.Hash32 {
	if b.PayloadBid != nil {
		return b.PayloadBid.BlockHash
	}
	return b.ExecutionPayload.BlockHash
}

// This Wrapper is meant to include all common objects across Ethereum Hard Fork Specs
type AgnosticExecutionPayload struct {
	FeeRecipient         bellatrix.ExecutionAddress
	GasLimit             uint64
	GasUsed              uint64
	Timestamp            uint64
	BaseFeePerGas        uint64
	BlockHash            phase0.Hash32
	Transactions         []bellatrix.Transaction
	AgnosticTransactions []AgnosticTransaction
	BlockNumber          uint64
	Withdrawals          []*capella.Withdrawal
	PayloadSize          uint32
}

func (f AgnosticBlock) Type() ModelType {
	return BlockModel
}

func (p AgnosticBlock) BlockGasFees() (*big.Int, *big.Int, error) {
	reward := new(big.Int)
	burn := new(big.Int)
	baseFee := new(big.Int).SetUint64(p.ExecutionPayload.BaseFeePerGas)

	if len(p.ExecutionPayload.AgnosticTransactions) == 0 {
		return reward, burn, fmt.Errorf("cannot calculate block reward: no transactions appended")
	}

	// 1000 ETH in Wei — sanity check threshold for logging
	maxReasonableTxFee := new(big.Int).Mul(big.NewInt(1000), big.NewInt(1000000000000000000))

	for _, tx := range p.ExecutionPayload.AgnosticTransactions {
		gasPrice := new(big.Int).SetUint64(tx.GasPrice)

		if gasPrice.Cmp(baseFee) < 0 {
			logrus.Warnf("Slot %d: Transaction gas price (%d) < base fee (%d), skipping",
				p.Slot, tx.GasPrice, p.ExecutionPayload.BaseFeePerGas)
			continue
		}

		gas := new(big.Int).SetUint64(tx.Gas)
		priorityFee := new(big.Int).Sub(gasPrice, baseFee)
		priorityFee.Mul(priorityFee, gas)
		baseFeeForTx := new(big.Int).Mul(new(big.Int).Set(baseFee), gas)

		if priorityFee.Cmp(maxReasonableTxFee) > 0 {
			logrus.Warnf("Slot %d: Priority fee %s Wei exceeds 1000 ETH, unusually high transaction",
				p.Slot, priorityFee.String())
		}

		reward.Add(reward, priorityFee)
		burn.Add(burn, baseFeeForTx)
	}

	return reward, burn, nil
}

func GetCustomBlock(block spec.VersionedSignedBeaconBlock) (AgnosticBlock, error) {
	switch block.Version {
	case spec.DataVersionPhase0:
		return NewPhase0Block(block), nil
	case spec.DataVersionAltair:
		return NewAltairBlock(block), nil
	case spec.DataVersionBellatrix:
		return NewBellatrixBlock(block), nil
	case spec.DataVersionCapella:
		return NewCapellaBlock(block), nil
	case spec.DataVersionDeneb:
		return NewDenebBlock(block), nil
	case spec.DataVersionElectra:
		return NewElectraBlock(block), nil
	case spec.DataVersionFulu:
		return NewFuluBlock(block), nil
	case spec.DataVersionGloas:
		return NewGloasBlock(block), nil
	default:
		return AgnosticBlock{}, fmt.Errorf("could not figure out the Beacon Block Fork Version: %s", block.Version)
	}
}

func NewPhase0Block(block spec.VersionedSignedBeaconBlock) AgnosticBlock {
	// make the compression of the block
	compressionMetrics, err := utils.CompressConsensusSignedBlock(block.Phase0)
	if err != nil {
		logrus.Errorf("unable to compress phase0 block %d - %s", block.Phase0.Message.Slot, err.Error())
	}

	root, err := block.Root()
	if err != nil {
		log.Fatalf("could not read root from block %d", block.Phase0.Message.Slot)
	}

	return AgnosticBlock{
		HardForkVersion:   spec.DataVersionPhase0,
		Slot:              block.Phase0.Message.Slot,
		ParentRoot:        block.Phase0.Message.ParentRoot,
		Root:              root,
		ProposerIndex:     block.Phase0.Message.ProposerIndex,
		Graffiti:          block.Phase0.Message.Body.Graffiti,
		Proposed:          true,
		Attestations:      block.Phase0.Message.Body.Attestations,
		Deposits:          block.Phase0.Message.Body.Deposits,
		ProposerSlashings: block.Phase0.Message.Body.ProposerSlashings,
		AttesterSlashings: block.Phase0.Message.Body.AttesterSlashings,
		VoluntaryExits:    block.Phase0.Message.Body.VoluntaryExits,
		SyncAggregate:     &altair.SyncAggregate{},
		ExecutionPayload: AgnosticExecutionPayload{
			FeeRecipient:  bellatrix.ExecutionAddress{},
			GasLimit:      0,
			GasUsed:       0,
			Timestamp:     0,
			BaseFeePerGas: 0,
			BlockHash:     phase0.Hash32{},
			Transactions:  make([]bellatrix.Transaction, 0),
			BlockNumber:   0,
			Withdrawals:   make([]*capella.Withdrawal, 0),
			PayloadSize:   uint32(0),
		}, // snappy
		SSZsize:           compressionMetrics.SSZsize,
		SnappySize:        compressionMetrics.SnappySize,
		CompressionTime:   compressionMetrics.CompressionTime,
		DecompressionTime: compressionMetrics.DecompressionTime,
	}
}

func NewAltairBlock(block spec.VersionedSignedBeaconBlock) AgnosticBlock {
	// make the compression of the block
	compressionMetrics, err := utils.CompressConsensusSignedBlock(block.Altair)
	if err != nil {
		logrus.Errorf("unable to compress altair block %d - %s", block.Altair.Message.Slot, err.Error())
	}
	root, err := block.Root()
	if err != nil {
		log.Fatalf("could not read root from block %d", block.Altair.Message.Slot)
	}
	return AgnosticBlock{
		HardForkVersion:   spec.DataVersionAltair,
		Slot:              block.Altair.Message.Slot,
		Root:              root,
		ParentRoot:        block.Altair.Message.ParentRoot,
		ProposerIndex:     block.Altair.Message.ProposerIndex,
		Graffiti:          block.Altair.Message.Body.Graffiti,
		Proposed:          true,
		Attestations:      block.Altair.Message.Body.Attestations,
		Deposits:          block.Altair.Message.Body.Deposits,
		ProposerSlashings: block.Altair.Message.Body.ProposerSlashings,
		AttesterSlashings: block.Altair.Message.Body.AttesterSlashings,
		VoluntaryExits:    block.Altair.Message.Body.VoluntaryExits,
		SyncAggregate:     block.Altair.Message.Body.SyncAggregate,
		ExecutionPayload: AgnosticExecutionPayload{
			FeeRecipient:  bellatrix.ExecutionAddress{},
			GasLimit:      0,
			GasUsed:       0,
			Timestamp:     0,
			BaseFeePerGas: 0,
			BlockHash:     phase0.Hash32{},
			Transactions:  make([]bellatrix.Transaction, 0),
			BlockNumber:   0,
			Withdrawals:   make([]*capella.Withdrawal, 0),
			PayloadSize:   uint32(0),
		}, // snappy
		SSZsize:           compressionMetrics.SSZsize,
		SnappySize:        compressionMetrics.SnappySize,
		CompressionTime:   compressionMetrics.CompressionTime,
		DecompressionTime: compressionMetrics.DecompressionTime,
	}
}

func NewBellatrixBlock(block spec.VersionedSignedBeaconBlock) AgnosticBlock {
	// make the compression of the block
	compressionMetrics, err := utils.CompressConsensusSignedBlock(block.Bellatrix)
	if err != nil {
		logrus.Errorf("unable to compress bellatrix block %d - %s", block.Bellatrix.Message.Slot, err.Error())
	}
	root, err := block.Root()
	if err != nil {
		log.Fatalf("could not read root from block %d", block.Bellatrix.Message.Slot)
	}
	return AgnosticBlock{
		HardForkVersion:   spec.DataVersionBellatrix,
		Slot:              block.Bellatrix.Message.Slot,
		Root:              root,
		ParentRoot:        block.Bellatrix.Message.ParentRoot,
		ProposerIndex:     block.Bellatrix.Message.ProposerIndex,
		Graffiti:          block.Bellatrix.Message.Body.Graffiti,
		Proposed:          true,
		Attestations:      block.Bellatrix.Message.Body.Attestations,
		Deposits:          block.Bellatrix.Message.Body.Deposits,
		ProposerSlashings: block.Bellatrix.Message.Body.ProposerSlashings,
		AttesterSlashings: block.Bellatrix.Message.Body.AttesterSlashings,
		VoluntaryExits:    block.Bellatrix.Message.Body.VoluntaryExits,
		SyncAggregate:     block.Bellatrix.Message.Body.SyncAggregate,
		ExecutionPayload: AgnosticExecutionPayload{
			FeeRecipient:  block.Bellatrix.Message.Body.ExecutionPayload.FeeRecipient,
			GasLimit:      block.Bellatrix.Message.Body.ExecutionPayload.GasLimit,
			GasUsed:       block.Bellatrix.Message.Body.ExecutionPayload.GasUsed,
			Timestamp:     block.Bellatrix.Message.Body.ExecutionPayload.Timestamp,
			BaseFeePerGas: binary.LittleEndian.Uint64(block.Bellatrix.Message.Body.ExecutionPayload.BaseFeePerGas[:]),
			BlockHash:     block.Bellatrix.Message.Body.ExecutionPayload.BlockHash,
			Transactions:  block.Bellatrix.Message.Body.ExecutionPayload.Transactions,
			BlockNumber:   block.Bellatrix.Message.Body.ExecutionPayload.BlockNumber,
			Withdrawals:   make([]*capella.Withdrawal, 0),
			PayloadSize:   uint32(0),
		}, // snappy
		SSZsize:           compressionMetrics.SSZsize,
		SnappySize:        compressionMetrics.SnappySize,
		CompressionTime:   compressionMetrics.CompressionTime,
		DecompressionTime: compressionMetrics.DecompressionTime,
	}
}

func NewCapellaBlock(block spec.VersionedSignedBeaconBlock) AgnosticBlock {
	// make the compression of the block
	compressionMetrics, err := utils.CompressConsensusSignedBlock(block.Capella)
	if err != nil {
		logrus.Errorf("unable to compress capella block %d - %s", block.Capella.Message.Slot, err.Error())
	}
	root, err := block.Root()
	if err != nil {
		log.Fatalf("could not read root from block %d", block.Capella.Message.Slot)
	}
	return AgnosticBlock{
		HardForkVersion:   spec.DataVersionCapella,
		Slot:              block.Capella.Message.Slot,
		Root:              root,
		ParentRoot:        block.Capella.Message.ParentRoot,
		ProposerIndex:     block.Capella.Message.ProposerIndex,
		Graffiti:          block.Capella.Message.Body.Graffiti,
		Proposed:          true,
		Attestations:      block.Capella.Message.Body.Attestations,
		Deposits:          block.Capella.Message.Body.Deposits,
		ProposerSlashings: block.Capella.Message.Body.ProposerSlashings,
		AttesterSlashings: block.Capella.Message.Body.AttesterSlashings,
		VoluntaryExits:    block.Capella.Message.Body.VoluntaryExits,
		SyncAggregate:     block.Capella.Message.Body.SyncAggregate,
		ExecutionPayload: AgnosticExecutionPayload{
			FeeRecipient:  block.Capella.Message.Body.ExecutionPayload.FeeRecipient,
			GasLimit:      block.Capella.Message.Body.ExecutionPayload.GasLimit,
			GasUsed:       block.Capella.Message.Body.ExecutionPayload.GasUsed,
			Timestamp:     block.Capella.Message.Body.ExecutionPayload.Timestamp,
			BaseFeePerGas: binary.LittleEndian.Uint64(block.Capella.Message.Body.ExecutionPayload.BaseFeePerGas[:]),
			BlockHash:     block.Capella.Message.Body.ExecutionPayload.BlockHash,
			Transactions:  block.Capella.Message.Body.ExecutionPayload.Transactions,
			BlockNumber:   block.Capella.Message.Body.ExecutionPayload.BlockNumber,
			Withdrawals:   block.Capella.Message.Body.ExecutionPayload.Withdrawals,
			PayloadSize:   uint32(0),
		}, // snappy
		BLSToExecutionChanges: block.Capella.Message.Body.BLSToExecutionChanges,
		SSZsize:               compressionMetrics.SSZsize,
		SnappySize:            compressionMetrics.SnappySize,
		CompressionTime:       compressionMetrics.CompressionTime,
		DecompressionTime:     compressionMetrics.DecompressionTime,
	}
}

func NewDenebBlock(block spec.VersionedSignedBeaconBlock) AgnosticBlock {
	// make the compression of the block
	compressionMetrics, err := utils.CompressConsensusSignedBlock(block.Deneb)
	if err != nil {
		logrus.Errorf("unable to compress deneb block %d - %s", block.Deneb.Message.Slot, err.Error())
	}
	root, err := block.Root()
	if err != nil {
		log.Fatalf("could not read root from block %d", block.Deneb.Message.Slot)
	}
	return AgnosticBlock{
		HardForkVersion:   spec.DataVersionDeneb,
		Slot:              block.Deneb.Message.Slot,
		Root:              root,
		ParentRoot:        block.Deneb.Message.ParentRoot,
		ProposerIndex:     block.Deneb.Message.ProposerIndex,
		Graffiti:          block.Deneb.Message.Body.Graffiti,
		Proposed:          true,
		Attestations:      block.Deneb.Message.Body.Attestations,
		Deposits:          block.Deneb.Message.Body.Deposits,
		ProposerSlashings: block.Deneb.Message.Body.ProposerSlashings,
		AttesterSlashings: block.Deneb.Message.Body.AttesterSlashings,
		VoluntaryExits:    block.Deneb.Message.Body.VoluntaryExits,
		SyncAggregate:     block.Deneb.Message.Body.SyncAggregate,
		ExecutionPayload: AgnosticExecutionPayload{
			FeeRecipient:  block.Deneb.Message.Body.ExecutionPayload.FeeRecipient,
			GasLimit:      block.Deneb.Message.Body.ExecutionPayload.GasLimit,
			GasUsed:       block.Deneb.Message.Body.ExecutionPayload.GasUsed,
			Timestamp:     block.Deneb.Message.Body.ExecutionPayload.Timestamp,
			BaseFeePerGas: block.Deneb.Message.Body.ExecutionPayload.BaseFeePerGas.Uint64(),
			BlockHash:     block.Deneb.Message.Body.ExecutionPayload.BlockHash,
			Transactions:  block.Deneb.Message.Body.ExecutionPayload.Transactions,
			BlockNumber:   block.Deneb.Message.Body.ExecutionPayload.BlockNumber,
			Withdrawals:   block.Deneb.Message.Body.ExecutionPayload.Withdrawals,
			PayloadSize:   uint32(0),
		}, // snappy
		BLSToExecutionChanges: block.Deneb.Message.Body.BLSToExecutionChanges,
		SSZsize:               compressionMetrics.SSZsize,
		SnappySize:            compressionMetrics.SnappySize,
		CompressionTime:       compressionMetrics.CompressionTime,
		DecompressionTime:     compressionMetrics.DecompressionTime,
	}
}

func NewElectraBlock(block spec.VersionedSignedBeaconBlock) AgnosticBlock {
	// make the compression of the block
	compressionMetrics, err := utils.CompressConsensusSignedBlock(block.Electra)
	if err != nil {
		logrus.Errorf("unable to compress deneb block %d - %s", block.Electra.Message.Slot, err.Error())
	}
	root, err := block.Root()
	if err != nil {
		log.Fatalf("could not read root from block %d", block.Electra.Message.Slot)
	}
	return AgnosticBlock{
		HardForkVersion:          spec.DataVersionElectra,
		Slot:                     block.Electra.Message.Slot,
		Root:                     root,
		ParentRoot:               block.Electra.Message.ParentRoot,
		ProposerIndex:            block.Electra.Message.ProposerIndex,
		Graffiti:                 block.Electra.Message.Body.Graffiti,
		Proposed:                 true,
		Attestations:             nil,
		ElectraAttestations:      block.Electra.Message.Body.Attestations,
		Deposits:                 block.Electra.Message.Body.Deposits,
		ProposerSlashings:        block.Electra.Message.Body.ProposerSlashings,
		AttesterSlashings:        nil,
		ElectraAttesterSlashings: block.Electra.Message.Body.AttesterSlashings,
		VoluntaryExits:           block.Electra.Message.Body.VoluntaryExits,
		SyncAggregate:            block.Electra.Message.Body.SyncAggregate,
		ExecutionPayload: AgnosticExecutionPayload{
			FeeRecipient:  block.Electra.Message.Body.ExecutionPayload.FeeRecipient,
			GasLimit:      block.Electra.Message.Body.ExecutionPayload.GasLimit,
			GasUsed:       block.Electra.Message.Body.ExecutionPayload.GasUsed,
			Timestamp:     block.Electra.Message.Body.ExecutionPayload.Timestamp,
			BaseFeePerGas: block.Electra.Message.Body.ExecutionPayload.BaseFeePerGas.Uint64(),
			BlockHash:     block.Electra.Message.Body.ExecutionPayload.BlockHash,
			Transactions:  block.Electra.Message.Body.ExecutionPayload.Transactions,
			BlockNumber:   block.Electra.Message.Body.ExecutionPayload.BlockNumber,
			Withdrawals:   block.Electra.Message.Body.ExecutionPayload.Withdrawals,
			PayloadSize:   uint32(0),
		}, // snappy
		BLSToExecutionChanges: block.Electra.Message.Body.BLSToExecutionChanges,
		SSZsize:               compressionMetrics.SSZsize,
		SnappySize:            compressionMetrics.SnappySize,
		CompressionTime:       compressionMetrics.CompressionTime,
		DecompressionTime:     compressionMetrics.DecompressionTime,
		ExecutionRequests:     block.Electra.Message.Body.ExecutionRequests,
	}
}

func NewFuluBlock(block spec.VersionedSignedBeaconBlock) AgnosticBlock {
	// make the compression of the block
	compressionMetrics, err := utils.CompressConsensusSignedBlock(block.Fulu)
	if err != nil {
		logrus.Errorf("unable to compress fulu block %d - %s", block.Fulu.Message.Slot, err.Error())
	}
	root, err := block.Root()
	if err != nil {
		log.Fatalf("could not read root from block %d", block.Fulu.Message.Slot)
	}
	return AgnosticBlock{
		HardForkVersion:          spec.DataVersionFulu,
		Slot:                     block.Fulu.Message.Slot,
		Root:                     root,
		ParentRoot:               block.Fulu.Message.ParentRoot,
		ProposerIndex:            block.Fulu.Message.ProposerIndex,
		Graffiti:                 block.Fulu.Message.Body.Graffiti,
		Proposed:                 true,
		Attestations:             nil,
		ElectraAttestations:      block.Fulu.Message.Body.Attestations,
		Deposits:                 block.Fulu.Message.Body.Deposits,
		ProposerSlashings:        block.Fulu.Message.Body.ProposerSlashings,
		AttesterSlashings:        nil,
		ElectraAttesterSlashings: block.Fulu.Message.Body.AttesterSlashings,
		VoluntaryExits:           block.Fulu.Message.Body.VoluntaryExits,
		SyncAggregate:            block.Fulu.Message.Body.SyncAggregate,
		ExecutionPayload: AgnosticExecutionPayload{
			FeeRecipient:  block.Fulu.Message.Body.ExecutionPayload.FeeRecipient,
			GasLimit:      block.Fulu.Message.Body.ExecutionPayload.GasLimit,
			GasUsed:       block.Fulu.Message.Body.ExecutionPayload.GasUsed,
			Timestamp:     block.Fulu.Message.Body.ExecutionPayload.Timestamp,
			BaseFeePerGas: block.Fulu.Message.Body.ExecutionPayload.BaseFeePerGas.Uint64(),
			BlockHash:     block.Fulu.Message.Body.ExecutionPayload.BlockHash,
			Transactions:  block.Fulu.Message.Body.ExecutionPayload.Transactions,
			BlockNumber:   block.Fulu.Message.Body.ExecutionPayload.BlockNumber,
			Withdrawals:   block.Fulu.Message.Body.ExecutionPayload.Withdrawals,
			PayloadSize:   uint32(0),
		}, // snappy
		BLSToExecutionChanges: block.Fulu.Message.Body.BLSToExecutionChanges,
		SSZsize:               compressionMetrics.SSZsize,
		SnappySize:            compressionMetrics.SnappySize,
		CompressionTime:       compressionMetrics.CompressionTime,
		DecompressionTime:     compressionMetrics.DecompressionTime,
		ExecutionRequests:     block.Fulu.Message.Body.ExecutionRequests,
	}
}

// NewGloasBlock wraps a Gloas (ePBS) block. The block no longer carries the
// execution payload: only the builder bid. The payload is attached later with
// ApplyExecutionPayloadEnvelope once its envelope is fetched; until then the
// payload fields hold what the bid commits to.
//
// ExecutionRequests holds parent_execution_requests: the requests of the
// parent's payload, which the consensus layer applies while processing THIS
// block (apply_parent_execution_payload), so they are attributed to this slot.
func NewGloasBlock(block spec.VersionedSignedBeaconBlock) AgnosticBlock {
	msg := block.Gloas.Message
	compressionMetrics, err := utils.CompressConsensusSignedBlock(block.Gloas)
	if err != nil {
		logrus.Errorf("unable to compress gloas block %d - %s", msg.Slot, err.Error())
	}
	root, err := block.Root()
	if err != nil {
		log.Fatalf("could not read root from block %d", msg.Slot)
	}

	var bid *gloas.ExecutionPayloadBid
	if msg.Body.SignedExecutionPayloadBid != nil {
		bid = msg.Body.SignedExecutionPayloadBid.Message
	}
	payload := AgnosticExecutionPayload{
		Transactions: make([]bellatrix.Transaction, 0),
	}
	if bid != nil {
		payload.FeeRecipient = bid.FeeRecipient
		payload.GasLimit = bid.GasLimit
		payload.BlockHash = bid.BlockHash
	}

	return AgnosticBlock{
		HardForkVersion:          spec.DataVersionGloas,
		Slot:                     msg.Slot,
		Root:                     root,
		ParentRoot:               msg.ParentRoot,
		ProposerIndex:            msg.ProposerIndex,
		Graffiti:                 msg.Body.Graffiti,
		Proposed:                 true,
		Attestations:             nil,
		ElectraAttestations:      gloasAttestationsToElectra(msg.Body.Attestations),
		Deposits:                 msg.Body.Deposits,
		ProposerSlashings:        msg.Body.ProposerSlashings,
		AttesterSlashings:        nil,
		ElectraAttesterSlashings: gloasAttesterSlashingsToElectra(msg.Body.AttesterSlashings),
		VoluntaryExits:           msg.Body.VoluntaryExits,
		SyncAggregate:            msg.Body.SyncAggregate,
		ExecutionPayload:         payload,
		BLSToExecutionChanges:    msg.Body.BLSToExecutionChanges,
		SSZsize:                  compressionMetrics.SSZsize,
		SnappySize:               compressionMetrics.SnappySize,
		CompressionTime:          compressionMetrics.CompressionTime,
		DecompressionTime:        compressionMetrics.DecompressionTime,
		ExecutionRequests:        gloasExecutionRequestsToElectra(msg.Body.ParentExecutionRequests),
		PayloadBid:               bid,
		PayloadRevealed:          false,
	}
}

// ApplyExecutionPayloadEnvelope fills the execution payload of a Gloas block
// from its revealed envelope.
func (b *AgnosticBlock) ApplyExecutionPayloadEnvelope(envelope *gloas.ExecutionPayloadEnvelope) error {
	if envelope == nil || envelope.Payload == nil {
		return fmt.Errorf("empty execution payload envelope for slot %d", b.Slot)
	}
	if envelope.BeaconBlockRoot != b.Root {
		return fmt.Errorf("envelope for slot %d commits to block %s, not %s", b.Slot, envelope.BeaconBlockRoot, b.Root)
	}
	p := envelope.Payload
	if b.PayloadBid != nil && p.BlockHash != b.PayloadBid.BlockHash {
		return fmt.Errorf("envelope payload hash %s for slot %d does not match the bid hash %s", p.BlockHash, b.Slot, b.PayloadBid.BlockHash)
	}
	baseFee := uint64(0)
	if p.BaseFeePerGas != nil {
		baseFee = p.BaseFeePerGas.Uint64()
	}
	b.ExecutionPayload = AgnosticExecutionPayload{
		FeeRecipient:  p.FeeRecipient,
		GasLimit:      p.GasLimit,
		GasUsed:       p.GasUsed,
		Timestamp:     p.Timestamp,
		BaseFeePerGas: baseFee,
		BlockHash:     p.BlockHash,
		Transactions:  p.Transactions,
		BlockNumber:   p.BlockNumber,
		Withdrawals:   p.Withdrawals,
		PayloadSize:   b.ExecutionPayload.PayloadSize,
	}
	b.PayloadRevealed = true
	b.PayloadFetchFailed = false
	return nil
}

// DropExecutionPayload clears a Gloas block's payload back to what the bid
// commits to: the chain did not apply it, so its transactions and withdrawals
// never happened.
func (b *AgnosticBlock) DropExecutionPayload() {
	payload := AgnosticExecutionPayload{
		Transactions: make([]bellatrix.Transaction, 0),
		Timestamp:    b.ExecutionPayload.Timestamp,
	}
	if b.PayloadBid != nil {
		payload.FeeRecipient = b.PayloadBid.FeeRecipient
		payload.GasLimit = b.PayloadBid.GasLimit
		payload.BlockHash = b.PayloadBid.BlockHash
	}
	b.ExecutionPayload = payload
	b.PayloadRevealed = false
	b.PayloadFetchFailed = false
}

func gloasAttestationsToElectra(in []*gloas.Attestation) []*electra.Attestation {
	out := make([]*electra.Attestation, 0, len(in))
	for _, a := range in {
		if a == nil {
			continue
		}
		out = append(out, &electra.Attestation{
			AggregationBits: a.AggregationBits,
			Data:            a.Data,
			Signature:       a.Signature,
			CommitteeBits:   a.CommitteeBits,
		})
	}
	return out
}

func gloasIndexedAttestationToElectra(in *gloas.IndexedAttestation) *electra.IndexedAttestation {
	if in == nil {
		return nil
	}
	return &electra.IndexedAttestation{
		AttestingIndices: in.AttestingIndices,
		Data:             in.Data,
		Signature:        in.Signature,
	}
}

func gloasAttesterSlashingsToElectra(in []*gloas.AttesterSlashing) []*electra.AttesterSlashing {
	out := make([]*electra.AttesterSlashing, 0, len(in))
	for _, s := range in {
		if s == nil {
			continue
		}
		out = append(out, &electra.AttesterSlashing{
			Attestation1: gloasIndexedAttestationToElectra(s.Attestation1),
			Attestation2: gloasIndexedAttestationToElectra(s.Attestation2),
		})
	}
	return out
}

// gloasExecutionRequestsToElectra keeps the three validator request lists.
// Builder deposit and exit requests (EIP-8282) act on the builder registry,
// not on validators, so the validator metrics have no use for them.
func gloasExecutionRequestsToElectra(in *gloas.ExecutionRequests) *electra.ExecutionRequests {
	if in == nil {
		return &electra.ExecutionRequests{}
	}
	return &electra.ExecutionRequests{
		Deposits:       in.Deposits,
		Withdrawals:    in.Withdrawals,
		Consolidations: in.Consolidations,
	}
}

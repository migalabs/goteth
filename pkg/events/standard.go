package events

import (
	"context"
	"sync/atomic"

	apiv1 "github.com/attestantio/go-eth2-client/api/v1"
	"github.com/migalabs/goteth/pkg/clientapi"
	"github.com/migalabs/goteth/pkg/db"
	"github.com/migalabs/goteth/pkg/spec"
	"github.com/sirupsen/logrus"
)

var (
	log = logrus.WithField(
		"module", "Events",
	)
)

type Events struct {
	ctx            context.Context
	cli            *clientapi.APIClient
	SubscribedHead bool
	HeadChan       chan db.HeadEvent

	SubscribedFinalized   bool
	FinalizedChan         chan apiv1.FinalizedCheckpointEvent
	ReorgChan             chan apiv1.ChainReorgEvent
	DataColumnSidecarChan chan spec.DataColumnSidecarEventWrapper
	// Every execution payload bid the node accepts (Gloas). Only filled when
	// SubscribeToExecutionPayloadBidEvents subscribed.
	ExecutionPayloadBidChan chan spec.ExecutionPayloadBidRecord

	// SubscribedDataColumns turns true once the data_column_sidecar subscription
	// is established; while false, blob arrival timings are not being recorded.
	// Pointer so Events stays copyable (atomic values must not be copied); read
	// by the prometheus updater goroutine.
	SubscribedDataColumns *atomic.Bool
}

func NewEventsObj(iCtx context.Context, iCli *clientapi.APIClient) Events {
	return Events{
		ctx:                 iCtx,
		cli:                 iCli,
		SubscribedHead:      false,
		HeadChan:            make(chan db.HeadEvent, 32),
		SubscribedFinalized: false,
		FinalizedChan:       make(chan apiv1.FinalizedCheckpointEvent),
		ReorgChan:           make(chan apiv1.ChainReorgEvent),
		// Buffered like HeadChan: HandleDataColumnSidecarEvent does a blocking send, so
		// a full channel stalls the SSE reader and with it head ingestion. Sized much
		// larger than the old blob channel on purpose: PeerDAS emits one event per data
		// *column*, so a single block can produce up to 128 events (NUMBER_OF_COLUMNS)
		// instead of the <=6 blob events it used to, all arriving in a burst.
		DataColumnSidecarChan: make(chan spec.DataColumnSidecarEventWrapper, 1024),
		// Buffered for the same reason: the send blocks, and builders bid in
		// bursts in the last part of a slot. 1024 holds many slots' worth on
		// the testnets, where the node sees a handful of bids per slot.
		ExecutionPayloadBidChan: make(chan spec.ExecutionPayloadBidRecord, 1024),
		SubscribedDataColumns:   new(atomic.Bool),
	}
}

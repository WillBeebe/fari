package limits

import "testing"

func TestTablesMatchPlan(t *testing.T) {
	wantV0 := Limits{
		SourceBytes:    1 << 20,
		Instructions:   256,
		ExpandedWork:   256,
		LoopCount:      256,
		StreamIfs:      6,
		HandlerDepth:   6,
		LiteralBytes:   128,
		InputTextBytes: 128,
		InputSymbols:   256,
		FrameSymbols:   256,
		StreamSymbols:  4096,
		EnvelopeBytes:  2 << 10,
		MailboxDepth:   32,
		Restarts:       16,
		MailboxBytes:   1 << 20,
		ChannelBytes:   1 << 20,
		MemoryPageRows: 4096,
		Actors:         64,
		Tickets:        256,
		ScoreVoices:    2,
	}
	wantV1 := Limits{
		SourceBytes:    16 << 20,
		Instructions:   4096,
		ExpandedWork:   4096,
		LoopCount:      4096,
		StreamIfs:      96,
		HandlerDepth:   96,
		LiteralBytes:   2048,
		InputTextBytes: 64 << 10,
		InputSymbols:   4096,
		FrameSymbols:   4096,
		StreamSymbols:  65536,
		EnvelopeBytes:  32 << 10,
		MailboxDepth:   512,
		Restarts:       256,
		MailboxBytes:   16 << 20,
		ChannelBytes:   16 << 20,
		MemoryPageRows: 65536,
		Actors:         16384,
		Tickets:        65536,
		ScoreVoices:    16,
	}
	if V0 != wantV0 {
		t.Fatalf("V0 = %+v, want %+v", V0, wantV0)
	}
	if V1 != wantV1 {
		t.Fatalf("V1 = %+v, want %+v", V1, wantV1)
	}
}

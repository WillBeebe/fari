package spec

import "math/big"

// CoverageColumn describes the finite or open domain of one match scrutinee column.
type CoverageColumn struct {
	Name      string
	IsBool    bool
	IsOpen    bool // e.g. text, UInt, unknown
	Variants  []CoverageVariant
	RangeLow  *big.Int // inclusive, for bounded numeric domains
	RangeHigh *big.Int
	HasRange  bool
}

// CoverageVariant is one constructor in a closed choice domain.
type CoverageVariant struct {
	Name       string
	Arity      int
	SubColumns []CoverageColumn
	Impossible bool // true when GADT index equality yields a contradiction
}

// CoverageRow represents one match arm in the pattern matrix.
type CoverageRow struct {
	Index    int
	Patterns []Pattern
	Guarded  bool
	Span     Span
}

// CoverageResult summarizes exhaustiveness and redundancy analysis.
type CoverageResult struct {
	Exhaustive   bool
	TotalTuples  int
	Covered      int
	MissingCount int
	Witnesses    []string // concrete uncovered tuple strings
	ShadowedRows []int    // 0-based indices into input rows
}

// BoundProver is the contract implemented by Package C (wire/fari4/bounds).
type BoundProver interface {
	// Prove attempts to prove goal from premises under prof.
	// When proved is true, cert is a self-contained replayable ProofCert.
	// When a compiler limit is hit, diag carries F4-LIMIT.
	// When disproved/unknown, diag carries F4-BOUND (with optional counterexample witness).
	Prove(premises []Constraint, goal Constraint, prof Profile, span Span) (cert ProofCert, proved bool, diag *Diag)

	// VerifyProof independently replays cert and checks its PremiseDigest.
	// Returns a *Diag with F4-PROOF (or F4-LIMIT) on any mismatch or tampering.
	VerifyProof(cert ProofCert, prof Profile) *Diag

	// CheckCoverage checks pattern matrix exhaustiveness (F4-COVER) and shadowing (F4-SHADOW).
	CheckCoverage(cols []CoverageColumn, rows []CoverageRow, prof Profile, span Span) (CoverageResult, []*Diag)

	// ParseUnitLiteral parses raw digits + unit suffix into normalized value and Dim.
	ParseUnitLiteral(raw, suffix string, span Span) (*big.Int, Dim, *Diag)

	// EvalRecursionBound computes W(0)=fallback, W(d+1)=local+branching*W(d), saturating at cap+1.
	EvalRecursionBound(localCost, branching, depth, fallback, cap uint64) (steps uint64, fits bool)

	// EvalHedgeBound computes nodes = 1+K*(D-1) and tickets = nodes*(A+1) with uint64 overflow safety.
	EvalHedgeBound(arms, keep, depth, cap uint64) (nodes, tickets uint64, fits bool)
}

// UseChecker is the contract implemented by Package D (wire/fari4/uses).
type UseChecker interface {
	// JoinExits joins two reachable ExitStates of the same ExitKind.
	// Keeps common facts, intersects affine rights (recording dropped origins),
	// requires matching linear origins in compatible states (else F4-USE),
	// unions facts/effects and intersects reader sets.
	JoinExits(a, b ExitState, span Span) (ExitState, *Diag)

	// JoinExitMaps merges two ExitMaps by ExitKind.
	JoinExitMaps(a, b ExitMap, span Span) (ExitMap, []*Diag)

	// CheckDischarged verifies no live linear origin remains (affine origins are dropped).
	CheckDischarged(live map[OriginID]ResourceEntry, allowed map[OriginID]bool, span Span) (dropped []OriginID, diags []*Diag)

	// CheckScopeEscape verifies no resource or type escapes scope s.
	CheckScopeEscape(scope ScopeID, t Type, eff EffectRow, span Span) *Diag

	// CheckFlow checks whether valueLabel under pc may flow to sinkAudience.
	CheckFlow(valueLabel, pc, sinkAudience Label, span Span, reason string) *Diag

	// CheckClosureCapture checks whether a Fn (reusable) or Once closure may capture entries.
	CheckClosureCapture(once bool, captures []ResourceEntry, span Span) *Diag

	// CheckPatchCompose verifies patch p1 (from1->to1) composes with p2 (from2->to2) in the same scope.
	CheckPatchCompose(p1, p2 *TPatch, span Span) (*TPatch, *Diag)
}

// FrameStepReq describes a single base Fari 9-act transition check.
type FrameStepReq struct {
	Circuit    ScopeID
	Sender     string
	Kind       string
	MinLen     uint64
	MaxLen     uint64
	RefCircuit ScopeID
	RefID      string
	FrameID    string
	Span       Span
}

// ActorMeshReq describes an actor/pool deployment for admission checking.
type ActorMeshReq struct {
	Pools          map[string]uint64 // pool name -> shared worker threads
	Deployments    []ActorDeploySpec
	PendingPerRecv map[string]uint64
	CumulativeSent uint64
	Sends          []ActorSendSpec
	Span           Span
}

type ActorDeploySpec struct {
	Name    string
	Count   uint64
	Pool    string // empty if unpooled
	Threads uint64
	Serial  bool
}

type ActorSendSpec struct {
	Recipients []string // length 1 for single send, N for pool send
}

// ActorMeshAdmission is the computed actor/worker/ticket admission totals.
type ActorMeshAdmission struct {
	Actors         uint64
	Workers        uint64
	NewTickets     uint64
	TotalTickets   uint64
	MaxOutstanding uint64
}

// SessionChecker is the contract implemented by Package E (wire/fari4/sessions).
type SessionChecker interface {
	// CheckActorMesh verifies actor, worker-slot, cumulative ticket, and per-recipient queue bounds.
	CheckActorMesh(req ActorMeshReq, prof Profile) (ActorMeshAdmission, *Diag)

	// CheckProtocol verifies a declared protocol against base grammar rules and duality.
	CheckProtocol(proto ProtocolDefIR, codecs CodecRegistry, prof Profile) []*Diag

	// CheckTallyQuorum verifies literal quorum >= 1 (F4-BOUND) and matching round scopes (F4-SCOPE).
	CheckTallyQuorum(roundA, roundB ScopeID, hasRoundB bool, quorum *uint64, span Span) *Diag
}

// CodecRegistry is the contract implemented by Package F (wire/fari4/spelling).
type CodecRegistry interface {
	// DerivePacked1 computes the canonical Packed1 descriptor and size bounds for a closed type.
	DerivePacked1(t Type, carrier string, span Span) (CodecDescriptor, *Diag)

	// CheckWireFit verifies whether a type encoded with family fits in frame or stream limits.
	CheckWireFit(t Type, family string, isStream bool, prof Profile, span Span) *Diag

	// ComputeInterfaceDigest returns the deterministic SHA-256 under fari/interface/1.
	ComputeInterfaceDigest(mod *ModuleIR) (string, error)

	// ComputeTypeDigests returns per-declaration SHA-256 digests under fari/types/1.
	ComputeTypeDigests(mod *ModuleIR) (map[string]string, error)

	// SourcePCMBytes computes exact source-only 32 kHz stereo 16-bit PCM bytes (512 * (42 + B - 3G)).
	SourcePCMBytes(source []byte) (bytesLen, glyphMatches, cells, pcmBytes, durationMS uint64)

	// PayloadPCMBytes computes exact payload-only PCM bytes (512 * 2 * N).
	PayloadPCMBytes(tokens uint64) (cells, pcmBytes, durationMS uint64, ok bool)
}

// ActivationNode is one node in a reactive activation graph (Chapter 07).
type ActivationNode struct {
	ID            string
	ExternalRoot  bool
	AmbientClock  bool
	UnknownEffect bool
	UnboundedFan  bool
	RenewsBudget  bool
	Label         Label
	Span          Span
}

// ActivationEdge is a directed edge within one reaction.
type ActivationEdge struct {
	From          string
	To            string
	DecreasesRank bool
	FanOut        uint64
	Span          Span
}

// CostAnalyzer is the contract implemented by Package G (wire/fari4/cost).
type CostAnalyzer interface {
	Seq(a, b CostSummary) CostSummary
	Branch(a, b CostSummary) CostSummary
	Parallel(a, b CostSummary, spawnJoinDepth uint64) CostSummary
	Loop(body CostSummary, count uint64) CostSummary
	CheckAdmission(cs CostSummary, prof Profile, span Span) *Diag
	CheckCausalGraph(nodes []ActivationNode, edges []ActivationEdge, span Span) *Diag
	CheckMounted(windows, rowsPerWindow uint64, prof Profile, span Span) (uint64, *Diag)
	CheckWindowedSearch(windowBytes, overlapBytes, strideBytes, maxPhraseBytes uint64, span Span) *Diag
}

// CheckerDeps bundles the injected specialist implementations for Package B (core).
type CheckerDeps struct {
	Bounds   BoundProver
	Uses     UseChecker
	Sessions SessionChecker
	Codecs   CodecRegistry
	Cost     CostAnalyzer
}

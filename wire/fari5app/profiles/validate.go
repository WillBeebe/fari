package profiles

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// validateProfiles performs deep P4 cross-profile soundness, serializability,
// migration approval, idempotency, retry safety, protocol reachability, and
// identifier collision validation.
func validateProfiles(prog *ir.Program, selected []ProfileKind) ir.DiagList {
	var diags ir.DiagList

	// Reject any import referencing Nexum to keep P4 generated applications Nexum-free.
	for _, imp := range prog.Imports {
		lower := strings.ToLower(imp.Module)
		if strings.Contains(lower, "nexum") {
			diags.Add(ir.NewDiag(ir.ErrEffect, imp.Span, "P4 application profile forbids mandatory Nexum import %q", imp.Module))
		}
	}

	hasProfile := func(p ProfileKind) bool {
		return slices.Contains(selected, p)
	}

	// Track top-level Go symbol names emitted into the generated package to catch collisions early.
	reservedRuntimeSymbols := map[string]bool{
		"VersionPins":        true,
		"AppError":           true,
		"ResultValue":        true,
		"JsonPresence":       true,
		"Validatable":        true,
		"TraceEvent":         true,
		"TraceRecorder":      true,
		"CurrentVersionPins": true,
		"NewAppError":        true,
		"AppErrorCode":       true,
		"CanonicalJSON":      true,
		"CanonicalDigest":    true,
		"DecodeStrictJSON":   true,
		"NewTraceRecorder":   true,
	}
	if hasProfile(ProfileStore) {
		for _, sym := range []string{
			"StoreSnapshot", "IdempotencyEntry", "MigrationRecord",
			"StoreCheckpoint", "HostCommitBackend", "HostMigrationApprover",
		} {
			reservedRuntimeSymbols[sym] = true
		}
	}
	if hasProfile(ProfileService) {
		for _, sym := range []string{
			"DispatchRequest", "DispatchResponse", "AuthRequest",
			"AuthPrincipal", "HostAuthenticator",
		} {
			reservedRuntimeSymbols[sym] = true
		}
	}
	if hasProfile(ProfileWorkflow) {
		for _, sym := range []string{
			"WorkflowStatus", "WorkflowPending", "WorkflowRunning",
			"WorkflowCompleted", "WorkflowCompensating", "WorkflowCompensated",
			"WorkflowFailed", "HostCheckpointStore",
		} {
			reservedRuntimeSymbols[sym] = true
		}
	}
	if hasProfile(ProfileProtocol) {
		for _, sym := range []string{
			"ProtocolTransitionSpec", "ProtocolStepRecord", "ProtocolSnapshot",
		} {
			reservedRuntimeSymbols[sym] = true
		}
	}
	if hasProfile(ProfileCLI) {
		for _, sym := range []string{
			"CLIArgMeta", "CLIFlagMeta", "CLICommandMeta",
			"CLIInvocation", "CLIHostTransport",
		} {
			reservedRuntimeSymbols[sym] = true
		}
	}
	if hasProfile(ProfileClient) {
		for _, sym := range []string{
			"TransportRequest", "TransportResponse", "ClientTransport",
			"ClientCredentialsProvider", "ClientBackoffHook", "ClientEndpointMeta",
			"HTTPClientTransport", "NewHTTPClientTransport",
		} {
			reservedRuntimeSymbols[sym] = true
		}
	}
	usedGoSymbols := make(map[string]string)
	claimGoSymbol := func(goSym, kind string, sp ir.Span) {
		if reservedRuntimeSymbols[goSym] {
			diags.Add(ir.NewDiag(ir.ErrKind, sp, "%s Go identifier %q collides with reserved P4 runtime type", kind, goSym))
			return
		}
		if prev, exists := usedGoSymbols[goSym]; exists {
			diags.Add(ir.NewDiag(ir.ErrKind, sp, "%s Go identifier %q collides with %s", kind, goSym, prev))
			return
		}
		usedGoSymbols[goSym] = kind
	}

	for _, td := range prog.Types {
		if td.Name == "" {
			diags.Add(ir.NewDiag(ir.ErrKind, td.Span, "type declaration requires non-empty name"))
			continue
		}
		claimGoSymbol(goExported(td.Name), "type "+td.Name, td.Span)
	}

	// Build route lookup map across services.
	type routeEntry struct {
		svc   ir.ServiceSpec
		route ir.RouteSpec
	}
	routesByName := make(map[string][]routeEntry)
	routesByQualified := make(map[string]routeEntry)

	// Validate Stores.
	seenStores := make(map[string]ir.Span)
	for _, st := range prog.Stores {
		if st.Name == "" {
			diags.Add(ir.NewDiag(ir.ErrKind, st.Span, "store spec requires non-empty name"))
			continue
		}
		if prev, dup := seenStores[st.Name]; dup {
			diags.Add(ir.NewDiag(ir.ErrKind, st.Span, "duplicate store %q", st.Name).WithRelated(prev, "previously declared here"))
			continue
		}
		seenStores[st.Name] = st.Span
		if hasProfile(ProfileStore) {
			claimGoSymbol(goExported(st.Name), "store "+st.Name, st.Span)
		}
		switch st.Kind {
		case "", ir.StoreKV, ir.StoreRelational, ir.StoreEventLog, ir.StoreDocument:
		default:
			diags.Add(ir.NewDiag(ir.ErrKind, st.Span, "store %q has invalid StoreKind %q", st.Name, st.Kind))
		}
		if st.Version == "" {
			diags.Add(ir.NewDiag(ir.ErrKind, st.Span, "store %q requires non-empty schema version", st.Name))
		}
		if len(st.Entities) == 0 {
			diags.Add(ir.NewDiag(ir.ErrBound, st.Span, "store %q requires at least one entity", st.Name))
		}
		seenEntities := make(map[string]ir.EntitySpec, len(st.Entities))
		seenEntityGo := make(map[string]string, len(st.Entities))
		for _, ent := range st.Entities {
			if ent.Name == "" {
				diags.Add(ir.NewDiag(ir.ErrKind, ent.Span, "store %q entity requires non-empty name", st.Name))
				continue
			}
			if _, dup := seenEntities[ent.Name]; dup {
				diags.Add(ir.NewDiag(ir.ErrKind, ent.Span, "duplicate entity %q in store %q", ent.Name, st.Name))
				continue
			}
			entGo := goExported(ent.Name)
			if prevEnt, dupGo := seenEntityGo[entGo]; dupGo {
				diags.Add(ir.NewDiag(ir.ErrKind, ent.Span, "store %q entity %q Go identifier %q collides with entity %q", st.Name, ent.Name, entGo, prevEnt))
			} else {
				seenEntityGo[entGo] = ent.Name
			}
			seenEntities[ent.Name] = ent
			if ent.MaxRecords == 0 {
				diags.Add(ir.NewDiag(ir.ErrBound, ent.Span, "store %q entity %q requires positive MaxRecords", st.Name, ent.Name))
			}
			if ent.KeyType == nil || ent.ValueType == nil {
				diags.Add(ir.NewDiag(ir.ErrType, ent.Span, "store %q entity %q requires both KeyType and ValueType", st.Name, ent.Name))
				continue
			}
			if !ir.IsOrderedKey(prog, ent.KeyType) {
				diags.Add(ir.NewDiag(ir.ErrType, ent.Span, "store %q entity %q key type %s must support deterministic ordering", st.Name, ent.Name, ent.KeyType))
			}
			if ok, reason := ir.IsSerializable(prog, ent.KeyType); !ok {
				diags.Add(ir.NewDiag(ir.ErrSerializable, ent.Span, "store %q entity %q key not serializable: %s", st.Name, ent.Name, reason))
			}
			if ok, reason := ir.IsSerializable(prog, ent.ValueType); !ok {
				diags.Add(ir.NewDiag(ir.ErrSerializable, ent.Span, "store %q entity %q value not serializable: %s", st.Name, ent.Name, reason))
			}
			valRec := resolveRecordType(prog, ent.ValueType)
			if (len(ent.Indexes) > 0 || len(ent.UniqueConstraints) > 0) && valRec == nil {
				diags.Add(ir.NewDiag(ir.ErrType, ent.Span, "store %q entity %q indexes/unique constraints require record ValueType", st.Name, ent.Name))
			}
			for _, idx := range ent.Indexes {
				if idx == "" {
					diags.Add(ir.NewDiag(ir.ErrKind, ent.Span, "store %q entity %q has empty index field name", st.Name, ent.Name))
				} else if valRec != nil && !recordHasField(valRec, idx) {
					diags.Add(ir.NewDiag(ir.ErrScope, ent.Span, "store %q entity %q index references unknown field %q", st.Name, ent.Name, idx))
				}
			}
			for _, uq := range ent.UniqueConstraints {
				if uq == "" {
					diags.Add(ir.NewDiag(ir.ErrKind, ent.Span, "store %q entity %q has empty unique constraint field name", st.Name, ent.Name))
				} else if valRec != nil && !recordHasField(valRec, uq) {
					diags.Add(ir.NewDiag(ir.ErrScope, ent.Span, "store %q entity %q unique constraint references unknown field %q", st.Name, ent.Name, uq))
				}
			}
		}

		seenTxs := make(map[string]bool, len(st.Transactions))
		for _, tx := range st.Transactions {
			if tx.Name == "" || seenTxs[tx.Name] {
				diags.Add(ir.NewDiag(ir.ErrKind, tx.Span, "invalid or duplicate transaction plan %q in store %q", tx.Name, st.Name))
			}
			seenTxs[tx.Name] = true
			if tx.MaxOps == 0 {
				diags.Add(ir.NewDiag(ir.ErrBound, tx.Span, "store transaction %s.%s requires positive MaxOps", st.Name, tx.Name))
			}
			if len(tx.Reads) == 0 && len(tx.Writes) == 0 {
				diags.Add(ir.NewDiag(ir.ErrBound, tx.Span, "store transaction %s.%s must declare at least one read or write entity", st.Name, tx.Name))
			}
			for _, rd := range tx.Reads {
				if _, ok := seenEntities[rd]; !ok {
					diags.Add(ir.NewDiag(ir.ErrScope, tx.Span, "store transaction %s.%s reads unknown entity %q", st.Name, tx.Name, rd))
				}
			}
			for _, wr := range tx.Writes {
				if _, ok := seenEntities[wr]; !ok {
					diags.Add(ir.NewDiag(ir.ErrScope, tx.Span, "store transaction %s.%s writes unknown entity %q", st.Name, tx.Name, wr))
				}
			}
		}

		// Migrations: every migration must require explicit host approval, have non-empty
		// versions and steps, and form a DAG (no self-loops or cycles).
		seenMigID := make(map[string]ir.Span, len(st.Migrations))
		adj := make(map[string][]string, len(st.Migrations))
		seenEdges := make(map[string]bool, len(st.Migrations))
		for _, mig := range st.Migrations {
			if mig.ID == "" {
				diags.Add(ir.NewDiag(ir.ErrKind, mig.Span, "store %q migration requires non-empty ID", st.Name))
				continue
			}
			if prev, dup := seenMigID[mig.ID]; dup {
				diags.Add(ir.NewDiag(ir.ErrKind, mig.Span, "duplicate migration ID %q in store %q", mig.ID, st.Name).WithRelated(prev, "previously declared here"))
				continue
			}
			seenMigID[mig.ID] = mig.Span
			if !mig.RequiresHostApproval {
				diags.Add(ir.NewDiag(ir.ErrAuth, mig.Span, "store %q migration %q must require explicit host approval", st.Name, mig.ID))
			}
			if mig.FromVersion == "" || mig.ToVersion == "" {
				diags.Add(ir.NewDiag(ir.ErrKind, mig.Span, "store %q migration %q requires non-empty FromVersion and ToVersion", st.Name, mig.ID))
			} else if mig.FromVersion == mig.ToVersion {
				diags.Add(ir.NewDiag(ir.ErrProtocol, mig.Span, "store %q migration %q cannot transition version %q to itself", st.Name, mig.ID, mig.FromVersion))
			} else {
				edgeKey := mig.FromVersion + "->" + mig.ToVersion
				if seenEdges[edgeKey] {
					diags.Add(ir.NewDiag(ir.ErrProtocol, mig.Span, "store %q has duplicate migration transition %s", st.Name, edgeKey))
				}
				seenEdges[edgeKey] = true
				adj[mig.FromVersion] = append(adj[mig.FromVersion], mig.ToVersion)
			}
			if len(mig.Steps) == 0 {
				diags.Add(ir.NewDiag(ir.ErrBound, mig.Span, "store %q migration %q requires at least one migration step", st.Name, mig.ID))
			} else {
				for _, stepDesc := range mig.Steps {
					if strings.TrimSpace(stepDesc) == "" {
						diags.Add(ir.NewDiag(ir.ErrKind, mig.Span, "store %q migration %q contains empty step description", st.Name, mig.ID))
					}
				}
			}
		}
		if cycleNode, hasCycle := detectVersionCycle(adj); hasCycle {
			diags.Add(ir.NewDiag(ir.ErrProtocol, st.Span, "store %q migrations contain a version cycle involving %q", st.Name, cycleNode))
		}
	}

	// Validate Services.
	seenSvcs := make(map[string]ir.Span)
	for _, svc := range prog.Services {
		if svc.Name == "" {
			diags.Add(ir.NewDiag(ir.ErrKind, svc.Span, "service spec requires non-empty name"))
			continue
		}
		if prev, dup := seenSvcs[svc.Name]; dup {
			diags.Add(ir.NewDiag(ir.ErrKind, svc.Span, "duplicate service %q", svc.Name).WithRelated(prev, "previously declared here"))
			continue
		}
		seenSvcs[svc.Name] = svc.Span
		if hasProfile(ProfileService) {
			claimGoSymbol(goExported(svc.Name), "service "+svc.Name, svc.Span)
		}
		if svc.Version == "" {
			diags.Add(ir.NewDiag(ir.ErrKind, svc.Span, "service %q requires non-empty version", svc.Name))
		}
		if svc.StoreRef != "" && prog.LookupStore(svc.StoreRef) == nil {
			diags.Add(ir.NewDiag(ir.ErrScope, svc.Span, "service %q references unknown store %q", svc.Name, svc.StoreRef))
		}
		if len(svc.Routes) == 0 {
			diags.Add(ir.NewDiag(ir.ErrBound, svc.Span, "service %q requires at least one route", svc.Name))
		}
		seenRouteNames := make(map[string]ir.Span, len(svc.Routes))
		seenRouteGo := make(map[string]string, len(svc.Routes))
		seenRouteMethods := make(map[string]ir.Span, len(svc.Routes))
		for _, r := range svc.Routes {
			if r.Name == "" {
				diags.Add(ir.NewDiag(ir.ErrKind, r.Span, "route in service %q requires non-empty name", svc.Name))
				continue
			}
			if prev, dup := seenRouteNames[r.Name]; dup {
				diags.Add(ir.NewDiag(ir.ErrKind, r.Span, "duplicate route name %q in service %q", r.Name, svc.Name).WithRelated(prev, "previously declared here"))
				continue
			}
			seenRouteNames[r.Name] = r.Span
			rGo := goExported(r.Name)
			if prevR, dupGo := seenRouteGo[rGo]; dupGo {
				diags.Add(ir.NewDiag(ir.ErrKind, r.Span, "service %q route %q Go identifier %q collides with route %q", svc.Name, r.Name, rGo, prevR))
			} else {
				seenRouteGo[rGo] = r.Name
			}
			switch r.Method {
			case "GET", "POST", "PUT", "DELETE", "PATCH", "RPC":
			default:
				diags.Add(ir.NewDiag(ir.ErrProtocol, r.Span, "route %s.%s has unsupported method %q", svc.Name, r.Name, r.Method))
			}
			if r.Path == "" {
				diags.Add(ir.NewDiag(ir.ErrProtocol, r.Span, "route %s.%s requires non-empty path", svc.Name, r.Name))
			} else if r.Method != "RPC" && !strings.HasPrefix(r.Path, "/") {
				diags.Add(ir.NewDiag(ir.ErrProtocol, r.Span, "HTTP route %s.%s path %q must start with '/'", svc.Name, r.Name, r.Path))
			} else {
				sig := r.Method + " " + normalizeRouteTemplate(r.Path)
				if prevSig, dupSig := seenRouteMethods[sig]; dupSig {
					diags.Add(ir.NewDiag(ir.ErrProtocol, r.Span, "service %q has duplicate route pattern %s", svc.Name, sig).WithRelated(prevSig, "previously declared here"))
				}
				seenRouteMethods[sig] = r.Span
			}
			pathParams, pathErr := parseRoutePathParams(r.Path)
			if pathErr != nil {
				diags.Add(ir.NewDiag(ir.ErrProtocol, r.Span, "route %s.%s invalid path template %q: %v", svc.Name, r.Name, r.Path, pathErr))
			}
			if r.HandlerFn != "" && prog.LookupFunc(r.HandlerFn) == nil {
				diags.Add(ir.NewDiag(ir.ErrScope, r.Span, "route %s.%s references unknown handler function %q", svc.Name, r.Name, r.HandlerFn))
			}
			if r.InputType == nil || r.OutputType == nil {
				diags.Add(ir.NewDiag(ir.ErrType, r.Span, "route %s.%s requires non-nil InputType and OutputType", svc.Name, r.Name))
			} else {
				if ok, reason := ir.IsSerializable(prog, r.InputType); !ok {
					diags.Add(ir.NewDiag(ir.ErrSerializable, r.Span, "route %s.%s input type not serializable: %s", svc.Name, r.Name, reason))
				}
				if ok, reason := ir.IsSerializable(prog, r.OutputType); !ok {
					diags.Add(ir.NewDiag(ir.ErrSerializable, r.Span, "route %s.%s output type not serializable: %s", svc.Name, r.Name, reason))
				}
			}
			if r.ErrorType != nil {
				if ok, reason := ir.IsSerializable(prog, r.ErrorType); !ok {
					diags.Add(ir.NewDiag(ir.ErrSerializable, r.Span, "route %s.%s error type not serializable: %s", svc.Name, r.Name, reason))
				}
			}
			inRec := resolveRecordType(prog, r.InputType)
			if len(pathParams) > 0 {
				if inRec == nil {
					diags.Add(ir.NewDiag(ir.ErrScope, r.Span, "route %s.%s path params %v require record InputType", svc.Name, r.Name, pathParams))
				} else {
					for _, pp := range pathParams {
						_, fDecl := resolveFieldJSONName(inRec, pp)
						if fDecl == nil {
							diags.Add(ir.NewDiag(ir.ErrScope, r.Span, "route %s.%s path parameter {%s} does not match any field of %s", svc.Name, r.Name, pp, r.InputType))
						} else if !isQueryBindableScalar(prog, fDecl.Type) {
							diags.Add(ir.NewDiag(ir.ErrType, r.Span, "route %s.%s path parameter {%s} field %q of type %s must be a bindable scalar", svc.Name, r.Name, pp, fDecl.Name, fDecl.Type))
						}
					}
				}
			}
			if r.Method == "GET" || r.Method == "DELETE" {
				inRT := resolveType(prog, r.InputType)
				if inRT != nil && inRT.Kind != ir.TypeUnit {
					if inRec == nil {
						diags.Add(ir.NewDiag(ir.ErrType, r.Span, "route %s.%s (%s) input type %s must be Unit or a record of query-bindable scalar fields", svc.Name, r.Name, r.Method, r.InputType))
					} else {
						for _, f := range inRec.Fields {
							if !isQueryBindableScalar(prog, f.Type) {
								diags.Add(ir.NewDiag(ir.ErrType, r.Span, "route %s.%s (%s) field %q of type %s cannot be bound from query/path parameters", svc.Name, r.Name, r.Method, f.Name, f.Type))
							}
						}
					}
				}
			}
			if r.IdempotencyKeyExpr != "" && r.InputType != nil {
				fieldName := strings.TrimPrefix(r.IdempotencyKeyExpr, "input.")
				if inRec != nil {
					if !recordHasField(inRec, fieldName) {
						diags.Add(ir.NewDiag(ir.ErrScope, r.Span, "route %s.%s idempotency_key_expr %q does not match any field of %s", svc.Name, r.Name, r.IdempotencyKeyExpr, r.InputType))
					}
				} else if r.IdempotencyKeyExpr != "input" {
					diags.Add(ir.NewDiag(ir.ErrScope, r.Span, "route %s.%s idempotency_key_expr %q requires record InputType or 'input'", svc.Name, r.Name, r.IdempotencyKeyExpr))
				}
			}
			entry := routeEntry{svc: svc, route: r}
			routesByName[r.Name] = append(routesByName[r.Name], entry)
			routesByQualified[svc.Name+"."+r.Name] = entry
		}
	}

	// Validate Workflows.
	if hasProfile(ProfileWorkflow) {
		seenWfs := make(map[string]ir.Span)
		for _, wf := range prog.Workflows {
			if wf.Name == "" {
				diags.Add(ir.NewDiag(ir.ErrKind, wf.Span, "workflow spec requires non-empty name"))
				continue
			}
			if prev, dup := seenWfs[wf.Name]; dup {
				diags.Add(ir.NewDiag(ir.ErrKind, wf.Span, "duplicate workflow %q", wf.Name).WithRelated(prev, "previously declared here"))
				continue
			}
			seenWfs[wf.Name] = wf.Span
			claimGoSymbol(goExported(wf.Name)+"Checkpoint", "workflow "+wf.Name+" checkpoint", wf.Span)
			claimGoSymbol(goExported(wf.Name)+"Handlers", "workflow "+wf.Name+" handlers", wf.Span)
			claimGoSymbol(goExported(wf.Name)+"Runner", "workflow "+wf.Name+" runner", wf.Span)
			if len(wf.Steps) == 0 {
				diags.Add(ir.NewDiag(ir.ErrBound, wf.Span, "workflow %q requires at least one step", wf.Name))
			}
			if wf.CompensationOrder != "" && wf.CompensationOrder != "reverse_sequential" {
				diags.Add(ir.NewDiag(ir.ErrKind, wf.Span, "workflow %q has unsupported compensation_order %q (expected reverse_sequential)", wf.Name, wf.CompensationOrder))
			}
			if wf.StateType == nil {
				diags.Add(ir.NewDiag(ir.ErrType, wf.Span, "workflow %q requires non-nil StateType", wf.Name))
			} else if ok, reason := ir.IsSerializable(prog, wf.StateType); !ok {
				diags.Add(ir.NewDiag(ir.ErrSerializable, wf.Span, "workflow %q state type not serializable: %s", wf.Name, reason))
			}
			if wf.Checkpoint.StateType != nil && wf.StateType != nil && !typesStructurallyMatch(prog, wf.Checkpoint.StateType, wf.StateType) {
				diags.Add(ir.NewDiag(ir.ErrType, wf.Checkpoint.Span, "workflow %q checkpoint state type mismatches workflow StateType", wf.Name).
					WithExpectedInferred(wf.StateType.String(), wf.Checkpoint.StateType.String()))
			}
			if wf.InputType != nil {
				if ok, reason := ir.IsSerializable(prog, wf.InputType); !ok {
					diags.Add(ir.NewDiag(ir.ErrSerializable, wf.Span, "workflow %q input type not serializable: %s", wf.Name, reason))
				}
			}
			if wf.OutputType != nil {
				if ok, reason := ir.IsSerializable(prog, wf.OutputType); !ok {
					diags.Add(ir.NewDiag(ir.ErrSerializable, wf.Span, "workflow %q output type not serializable: %s", wf.Name, reason))
				}
			}
			seenSteps := make(map[string]ir.Span, len(wf.Steps))
			seenStepGo := make(map[string]string, len(wf.Steps))
			for _, st := range wf.Steps {
				if st.Name == "" {
					diags.Add(ir.NewDiag(ir.ErrKind, st.Span, "workflow %q step requires non-empty name", wf.Name))
					continue
				}
				if prev, dup := seenSteps[st.Name]; dup {
					diags.Add(ir.NewDiag(ir.ErrKind, st.Span, "duplicate step %q in workflow %q", st.Name, wf.Name).WithRelated(prev, "previously declared here"))
				}
				seenSteps[st.Name] = st.Span
				stGo := goExported(st.Name)
				if prevSt, dupGo := seenStepGo[stGo]; dupGo {
					diags.Add(ir.NewDiag(ir.ErrKind, st.Span, "workflow %q step %q Go identifier %q collides with step %q", wf.Name, st.Name, stGo, prevSt))
				} else {
					seenStepGo[stGo] = st.Name
				}
				if st.Fn == "" {
					diags.Add(ir.NewDiag(ir.ErrScope, st.Span, "workflow %q step %q requires non-empty Fn", wf.Name, st.Name))
				} else if fn := prog.LookupFunc(st.Fn); fn == nil {
					diags.Add(ir.NewDiag(ir.ErrScope, st.Span, "workflow %q step %q references missing Fn %q", wf.Name, st.Name, st.Fn))
				} else if wf.StateType != nil && !isWorkflowStateFunc(prog, fn, wf.StateType) {
					diags.Add(ir.NewDiag(ir.ErrType, st.Span, "workflow %q step %q Fn %q signature cannot bind to workflow state type %s", wf.Name, st.Name, st.Fn, wf.StateType))
				}
				if st.Compensator != "" {
					cfn := prog.LookupFunc(st.Compensator)
					if cfn == nil {
						if prog.LookupEffect(st.Compensator) != nil {
							diags.Add(ir.NewDiag(ir.ErrType, st.Span, "workflow %q step %q compensator %q is an effect, but P4 workflow compensators must bind to a compiled function (StateType) -> StateType | Result<StateType, _>", wf.Name, st.Name, st.Compensator))
						} else {
							diags.Add(ir.NewDiag(ir.ErrScope, st.Span, "workflow %q step %q references missing compensator %q", wf.Name, st.Name, st.Compensator))
						}
					} else if wf.StateType != nil && !isWorkflowStateFunc(prog, cfn, wf.StateType) {
						diags.Add(ir.NewDiag(ir.ErrType, st.Span, "workflow %q step %q compensator %q signature cannot bind to workflow state type %s", wf.Name, st.Name, st.Compensator, wf.StateType))
					}
				}
				validateRetryPolicy(&diags, st.Span, fmt.Sprintf("workflow %q step %q", wf.Name, st.Name), st.Retry)
			}
		}
	}

	// Validate Protocols.
	if hasProfile(ProfileProtocol) {
		seenProtos := make(map[string]ir.Span)
		for _, pr := range prog.Protocols {
			if pr.Name == "" {
				diags.Add(ir.NewDiag(ir.ErrKind, pr.Span, "protocol spec requires non-empty name"))
				continue
			}
			if prev, dup := seenProtos[pr.Name]; dup {
				diags.Add(ir.NewDiag(ir.ErrKind, pr.Span, "duplicate protocol %q", pr.Name).WithRelated(prev, "previously declared here"))
				continue
			}
			seenProtos[pr.Name] = pr.Span
			claimGoSymbol(goExported(pr.Name)+"Machine", "protocol "+pr.Name+" machine", pr.Span)
			if len(pr.Roles) < 2 {
				diags.Add(ir.NewDiag(ir.ErrProtocol, pr.Span, "protocol %q requires at least 2 roles", pr.Name))
			}
			roles := make(map[string]bool, len(pr.Roles))
			for _, role := range pr.Roles {
				if role == "" {
					diags.Add(ir.NewDiag(ir.ErrProtocol, pr.Span, "protocol %q has empty role name", pr.Name))
				} else if roles[role] {
					diags.Add(ir.NewDiag(ir.ErrProtocol, pr.Span, "protocol %q has duplicate role %q", pr.Name, role))
				}
				roles[role] = true
			}
			if pr.InitialState == "" {
				diags.Add(ir.NewDiag(ir.ErrProtocol, pr.Span, "protocol %q requires non-empty InitialState", pr.Name))
			}
			if len(pr.Terminals) == 0 {
				diags.Add(ir.NewDiag(ir.ErrProtocol, pr.Span, "protocol %q requires at least one terminal state", pr.Name))
			}
			if len(pr.Transitions) == 0 {
				diags.Add(ir.NewDiag(ir.ErrProtocol, pr.Span, "protocol %q requires at least one transition", pr.Name))
				continue
			}
			terms := make(map[string]bool, len(pr.Terminals))
			for _, t := range pr.Terminals {
				if t == "" {
					diags.Add(ir.NewDiag(ir.ErrProtocol, pr.Span, "protocol %q has empty terminal state", pr.Name))
				}
				terms[t] = true
			}
			if pr.InitialState != "" && terms[pr.InitialState] {
				diags.Add(ir.NewDiag(ir.ErrProtocol, pr.Span, "protocol %q initial state %q cannot also be a terminal state", pr.Name, pr.InitialState))
			}
			outAdj := make(map[string][]string)
			seenTrans := make(map[string]bool)
			for _, tr := range pr.Transitions {
				if tr.From == "" || tr.To == "" || tr.MessageName == "" {
					diags.Add(ir.NewDiag(ir.ErrProtocol, tr.Span, "protocol %q transition requires non-empty From, To, and MessageName", pr.Name))
					continue
				}
				if tr.Sender == "" || !roles[tr.Sender] {
					diags.Add(ir.NewDiag(ir.ErrProtocol, tr.Span, "protocol %q transition %q uses undeclared sender role %q", pr.Name, tr.MessageName, tr.Sender))
				}
				if tr.Receiver == "" || !roles[tr.Receiver] {
					diags.Add(ir.NewDiag(ir.ErrProtocol, tr.Span, "protocol %q transition %q uses undeclared receiver role %q", pr.Name, tr.MessageName, tr.Receiver))
				}
				if tr.Sender == tr.Receiver && tr.Sender != "" {
					diags.Add(ir.NewDiag(ir.ErrProtocol, tr.Span, "protocol %q transition %q cannot use identical sender and receiver role %q", pr.Name, tr.MessageName, tr.Sender))
				}
				if terms[tr.From] {
					diags.Add(ir.NewDiag(ir.ErrProtocol, tr.Span, "protocol %q terminal state %q cannot declare outgoing transition %q", pr.Name, tr.From, tr.MessageName))
				}
				tKey := tr.From + "|" + tr.Sender + "|" + tr.Receiver + "|" + tr.MessageName
				if seenTrans[tKey] {
					diags.Add(ir.NewDiag(ir.ErrProtocol, tr.Span, "protocol %q has ambiguous duplicate transition (%s -> %s via %s from %s)", pr.Name, tr.Sender, tr.Receiver, tr.MessageName, tr.From))
				}
				seenTrans[tKey] = true
				outAdj[tr.From] = append(outAdj[tr.From], tr.To)
				if tr.PayloadType != nil {
					if ok, reason := ir.IsSerializable(prog, tr.PayloadType); !ok {
						diags.Add(ir.NewDiag(ir.ErrSerializable, tr.Span, "protocol %q message %q payload not serializable: %s", pr.Name, tr.MessageName, reason))
					}
				}
			}
			// Verify all terminals are reachable from InitialState and no reachable non-terminal is a dead end.
			reachable := bfsReachable(pr.InitialState, outAdj)
			for _, term := range pr.Terminals {
				if term != "" && !reachable[term] {
					diags.Add(ir.NewDiag(ir.ErrProtocol, pr.Span, "protocol %q terminal state %q is unreachable from initial state %q", pr.Name, term, pr.InitialState))
				}
			}
			reachStates := make([]string, 0, len(reachable))
			for stName := range reachable {
				reachStates = append(reachStates, stName)
			}
			slices.Sort(reachStates)
			for _, stName := range reachStates {
				if stName != "" && !terms[stName] && len(outAdj[stName]) == 0 {
					diags.Add(ir.NewDiag(ir.ErrProtocol, pr.Span, "protocol %q non-terminal state %q has no outgoing transitions", pr.Name, stName))
				}
			}
		}
	}

	// Validate CLIs.
	if hasProfile(ProfileCLI) {
		seenCLIs := make(map[string]ir.Span)
		for _, cli := range prog.CLIs {
			if cli.Name == "" {
				diags.Add(ir.NewDiag(ir.ErrKind, cli.Span, "CLI spec requires non-empty name"))
				continue
			}
			if prev, dup := seenCLIs[cli.Name]; dup {
				diags.Add(ir.NewDiag(ir.ErrKind, cli.Span, "duplicate CLI %q", cli.Name).WithRelated(prev, "previously declared here"))
				continue
			}
			seenCLIs[cli.Name] = cli.Span
			claimGoSymbol(goExported(cli.Name)+"CLI", "CLI "+cli.Name, cli.Span)
			if len(cli.Commands) == 0 {
				diags.Add(ir.NewDiag(ir.ErrBound, cli.Span, "CLI %q requires at least one command", cli.Name))
			}
			seenCmds := make(map[string]ir.Span, len(cli.Commands))
			seenCmdGo := make(map[string]string, len(cli.Commands))
			for _, cmd := range cli.Commands {
				if cmd.Name == "" {
					diags.Add(ir.NewDiag(ir.ErrKind, cmd.Span, "CLI %q command requires non-empty name", cli.Name))
					continue
				}
				if cmd.Name == "help" {
					diags.Add(ir.NewDiag(ir.ErrKind, cmd.Span, "CLI %q command name %q is reserved for built-in help", cli.Name, cmd.Name))
				}
				if prev, dup := seenCmds[cmd.Name]; dup {
					diags.Add(ir.NewDiag(ir.ErrKind, cmd.Span, "duplicate command %q in CLI %q", cmd.Name, cli.Name).WithRelated(prev, "previously declared here"))
				}
				seenCmds[cmd.Name] = cmd.Span
				cmdGo := goExported(cmd.Name)
				if prevCmd, dupGo := seenCmdGo[cmdGo]; dupGo {
					diags.Add(ir.NewDiag(ir.ErrKind, cmd.Span, "CLI %q command %q Go identifier %q collides with command %q", cli.Name, cmd.Name, cmdGo, prevCmd))
				} else {
					seenCmdGo[cmdGo] = cmd.Name
				}
				if cmd.HandlerFn != "" && prog.LookupFunc(cmd.HandlerFn) == nil {
					diags.Add(ir.NewDiag(ir.ErrScope, cmd.Span, "CLI %q command %q references missing handler %q", cli.Name, cmd.Name, cmd.HandlerFn))
				}
				if cmd.RouteRef != "" {
					if _, ok := routesByQualified[cmd.RouteRef]; !ok {
						matches := routesByName[cmd.RouteRef]
						if len(matches) == 0 {
							diags.Add(ir.NewDiag(ir.ErrScope, cmd.Span, "CLI %q command %q references unknown route %q", cli.Name, cmd.Name, cmd.RouteRef))
						} else if len(matches) > 1 {
							diags.Add(ir.NewDiag(ir.ErrScope, cmd.Span, "CLI %q command %q route_ref %q is ambiguous across services; qualify as service.route", cli.Name, cmd.Name, cmd.RouteRef))
						}
					}
				}
				seenArgs := make(map[string]bool)
				seenFieldsGo := make(map[string]string)
				seenOptional := false
				for _, arg := range cmd.Args {
					if arg.Name == "" || seenArgs[arg.Name] {
						diags.Add(ir.NewDiag(ir.ErrKind, arg.Span, "invalid or duplicate arg %q in CLI %q command %q", arg.Name, cli.Name, cmd.Name))
					}
					seenArgs[arg.Name] = true
					aGo := goExported(arg.Name)
					if prevF, dupGo := seenFieldsGo[aGo]; dupGo {
						diags.Add(ir.NewDiag(ir.ErrKind, arg.Span, "CLI %q command %q arg %q Go field %q collides with %q", cli.Name, cmd.Name, arg.Name, aGo, prevF))
					} else {
						seenFieldsGo[aGo] = "arg " + arg.Name
					}
					if arg.Type == nil {
						diags.Add(ir.NewDiag(ir.ErrType, arg.Span, "CLI %q command %q arg %q requires non-nil Type", cli.Name, cmd.Name, arg.Name))
					} else if ok, reason := ir.IsSerializable(prog, arg.Type); !ok {
						diags.Add(ir.NewDiag(ir.ErrSerializable, arg.Span, "CLI %q command %q arg %q type not serializable: %s", cli.Name, cmd.Name, arg.Name, reason))
					}
					if arg.Required && seenOptional {
						diags.Add(ir.NewDiag(ir.ErrSyntax, arg.Span, "required positional arg %q cannot follow optional arg in CLI %q command %q", arg.Name, cli.Name, cmd.Name))
					}
					if !arg.Required {
						seenOptional = true
					}
				}
				seenFlags := make(map[string]bool)
				seenShorts := make(map[string]bool)
				for _, fl := range cmd.Flags {
					if fl.Name == "" || seenFlags[fl.Name] {
						diags.Add(ir.NewDiag(ir.ErrKind, fl.Span, "invalid or duplicate flag %q in CLI %q command %q", fl.Name, cli.Name, cmd.Name))
					}
					if fl.Name == "help" {
						diags.Add(ir.NewDiag(ir.ErrKind, fl.Span, "CLI %q command %q flag %q collides with built-in --help", cli.Name, cmd.Name, fl.Name))
					}
					seenFlags[fl.Name] = true
					flGo := goExported(fl.Name)
					if prevF, dupGo := seenFieldsGo[flGo]; dupGo {
						diags.Add(ir.NewDiag(ir.ErrKind, fl.Span, "CLI %q command %q flag %q Go field %q collides with %q", cli.Name, cmd.Name, fl.Name, flGo, prevF))
					} else {
						seenFieldsGo[flGo] = "flag " + fl.Name
					}
					if fl.Short != "" {
						if fl.Short == "h" {
							diags.Add(ir.NewDiag(ir.ErrKind, fl.Span, "CLI %q command %q short flag -h collides with built-in help", cli.Name, cmd.Name))
						}
						if len(fl.Short) != 1 || seenShorts[fl.Short] {
							diags.Add(ir.NewDiag(ir.ErrKind, fl.Span, "invalid or duplicate short flag %q in CLI %q command %q", fl.Short, cli.Name, cmd.Name))
						}
						seenShorts[fl.Short] = true
					}
					if fl.Type == nil {
						diags.Add(ir.NewDiag(ir.ErrType, fl.Span, "CLI %q command %q flag %q requires non-nil Type", cli.Name, cmd.Name, fl.Name))
					} else {
						if ok, reason := ir.IsSerializable(prog, fl.Type); !ok {
							diags.Add(ir.NewDiag(ir.ErrSerializable, fl.Span, "CLI %q command %q flag %q type not serializable: %s", cli.Name, cmd.Name, fl.Name, reason))
						}
						if fl.Default != "" {
							if err := validateCLIDefault(prog, fl.Type, fl.Default); err != nil {
								diags.Add(ir.NewDiag(ir.ErrType, fl.Span, "CLI %q command %q flag %q invalid default %q: %v", cli.Name, cmd.Name, fl.Name, fl.Default, err))
							}
						}
					}
				}
			}
		}
	}

	// Validate Clients.
	if hasProfile(ProfileClient) {
		seenClients := make(map[string]ir.Span)
		for _, cl := range prog.Clients {
			if cl.Name == "" {
				diags.Add(ir.NewDiag(ir.ErrKind, cl.Span, "client spec requires non-empty name"))
				continue
			}
			if prev, dup := seenClients[cl.Name]; dup {
				diags.Add(ir.NewDiag(ir.ErrKind, cl.Span, "duplicate client %q", cl.Name).WithRelated(prev, "previously declared here"))
				continue
			}
			seenClients[cl.Name] = cl.Span
			claimGoSymbol(goExported(cl.Name), "client "+cl.Name, cl.Span)
			if cl.TargetService == "" {
				diags.Add(ir.NewDiag(ir.ErrScope, cl.Span, "client %q requires non-empty TargetService", cl.Name))
				continue
			}
			targetSvc := prog.LookupService(cl.TargetService)
			if targetSvc == nil {
				diags.Add(ir.NewDiag(ir.ErrScope, cl.Span, "client %q references unknown service %q", cl.Name, cl.TargetService))
				continue
			}
			if len(cl.Endpoints) == 0 {
				diags.Add(ir.NewDiag(ir.ErrBound, cl.Span, "client %q requires at least one endpoint", cl.Name))
			}
			seenEPs := make(map[string]ir.Span, len(cl.Endpoints))
			seenEPGo := make(map[string]string, len(cl.Endpoints))
			for _, ep := range cl.Endpoints {
				if ep.Name == "" {
					diags.Add(ir.NewDiag(ir.ErrKind, ep.Span, "client %q endpoint requires non-empty name", cl.Name))
					continue
				}
				if prev, dup := seenEPs[ep.Name]; dup {
					diags.Add(ir.NewDiag(ir.ErrKind, ep.Span, "duplicate endpoint %q in client %q", ep.Name, cl.Name).WithRelated(prev, "previously declared here"))
				}
				seenEPs[ep.Name] = ep.Span
				epGo := goExported(ep.Name)
				if prevEP, dupGo := seenEPGo[epGo]; dupGo {
					diags.Add(ir.NewDiag(ir.ErrKind, ep.Span, "client %q endpoint %q Go identifier %q collides with %q", cl.Name, ep.Name, epGo, prevEP))
				} else {
					seenEPGo[epGo] = ep.Name
				}
				if ep.RouteRef == "" {
					diags.Add(ir.NewDiag(ir.ErrScope, ep.Span, "client %q endpoint %q requires non-empty RouteRef", cl.Name, ep.Name))
					continue
				}
				rt := lookupRouteInService(targetSvc, ep.RouteRef)
				if rt == nil {
					diags.Add(ir.NewDiag(ir.ErrScope, ep.Span, "client %q endpoint %q references unknown route %q in service %q", cl.Name, ep.Name, ep.RouteRef, targetSvc.Name))
					continue
				}
				if ep.InputType != nil {
					if ok, reason := ir.IsSerializable(prog, ep.InputType); !ok {
						diags.Add(ir.NewDiag(ir.ErrSerializable, ep.Span, "client %q endpoint %q input type not serializable: %s", cl.Name, ep.Name, reason))
					}
					if rt.InputType != nil && !typesStructurallyMatch(prog, ep.InputType, rt.InputType) {
						diags.Add(ir.NewDiag(ir.ErrType, ep.Span, "client %q endpoint %q input type mismatches route %q", cl.Name, ep.Name, rt.Name).
							WithExpectedInferred(rt.InputType.String(), ep.InputType.String()))
					}
				}
				if ep.OutputType != nil {
					if ok, reason := ir.IsSerializable(prog, ep.OutputType); !ok {
						diags.Add(ir.NewDiag(ir.ErrSerializable, ep.Span, "client %q endpoint %q output type not serializable: %s", cl.Name, ep.Name, reason))
					}
					if rt.OutputType != nil && !typesStructurallyMatch(prog, ep.OutputType, rt.OutputType) {
						diags.Add(ir.NewDiag(ir.ErrType, ep.Span, "client %q endpoint %q output type mismatches route %q", cl.Name, ep.Name, rt.Name).
							WithExpectedInferred(rt.OutputType.String(), ep.OutputType.String()))
					}
				}
				if ep.ErrorType != nil {
					if ok, reason := ir.IsSerializable(prog, ep.ErrorType); !ok {
						diags.Add(ir.NewDiag(ir.ErrSerializable, ep.Span, "client %q endpoint %q error type not serializable: %s", cl.Name, ep.Name, reason))
					}
					if rt.ErrorType != nil && !typesStructurallyMatch(prog, ep.ErrorType, rt.ErrorType) {
						diags.Add(ir.NewDiag(ir.ErrType, ep.Span, "client %q endpoint %q error type mismatches route %q", cl.Name, ep.Name, rt.Name).
							WithExpectedInferred(rt.ErrorType.String(), ep.ErrorType.String()))
					}
				}
				validateRetryPolicy(&diags, ep.Span, fmt.Sprintf("client %q endpoint %q", cl.Name, ep.Name), ep.Retry)
				// Safe retry check: retrying non-idempotent POST/PATCH/RPC without an idempotency key is rejected.
				if ep.Retry.MaxAttempts > 1 && (rt.Method == "POST" || rt.Method == "PATCH" || rt.Method == "RPC") && rt.IdempotencyKeyExpr == "" {
					diags.Add(ir.NewDiag(ir.ErrRetry, ep.Span, "client %q endpoint %q cannot auto-retry %s route %q without IdempotencyKeyExpr", cl.Name, ep.Name, rt.Method, rt.Name))
				}
			}
		}
	}

	return diags
}

func validateRetryPolicy(diags *ir.DiagList, sp ir.Span, owner string, rp ir.RetryPolicy) {
	switch rp.Backoff {
	case "", ir.BackoffFixed, ir.BackoffLinear, ir.BackoffExponential:
	default:
		diags.Add(ir.NewDiag(ir.ErrRetry, sp, "%s has invalid retry backoff %q", owner, rp.Backoff))
	}
	if rp.MaxBackoffMS > 0 && rp.InitialBackoffMS > rp.MaxBackoffMS {
		diags.Add(ir.NewDiag(ir.ErrBound, sp, "%s retry InitialBackoffMS (%d) exceeds MaxBackoffMS (%d)", owner, rp.InitialBackoffMS, rp.MaxBackoffMS))
	}
	if rp.MaxAttempts > 1 && !rp.IdempotentOnly {
		diags.Add(ir.NewDiag(ir.ErrRetry, sp, "%s retries require IdempotentOnly=true", owner))
	}
}

func parseRoutePathParams(path string) ([]string, error) {
	var params []string
	i := 0
	for i < len(path) {
		if path[i] == '}' {
			return nil, fmt.Errorf("unmatched '}' at byte %d", i)
		}
		if path[i] != '{' {
			i++
			continue
		}
		closeIdx := strings.IndexByte(path[i+1:], '}')
		if closeIdx < 0 {
			return nil, fmt.Errorf("unclosed '{' at byte %d", i)
		}
		name := path[i+1 : i+1+closeIdx]
		if name == "" || strings.Contains(name, "{") || strings.Contains(name, "/") {
			return nil, fmt.Errorf("malformed path parameter %q", "{"+name+"}")
		}
		params = append(params, name)
		i = i + 1 + closeIdx + 1
	}
	return params, nil
}

func normalizeRouteTemplate(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, p := range parts {
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") && len(p) > 2 {
			parts[i] = "{}"
		}
	}
	return "/" + strings.Join(parts, "/")
}

func validateCLIDefault(prog *ir.Program, t *ir.Type, raw string) error {
	rt := resolveType(prog, t)
	if rt == nil {
		return nil
	}
	if rt.Kind == ir.TypeOption {
		rt = resolveType(prog, rt.Elem)
		if rt == nil {
			return nil
		}
	}
	switch rt.Kind {
	case ir.TypeUtf8:
		if !utf8.ValidString(raw) {
			return fmt.Errorf("invalid utf-8")
		}
		if rt.Min > 0 && uint64(len(raw)) < rt.Min {
			return fmt.Errorf("length %d below min %d", len(raw), rt.Min)
		}
		if rt.Max > 0 && uint64(len(raw)) > rt.Max {
			return fmt.Errorf("length %d exceeds max %d", len(raw), rt.Max)
		}
	case ir.TypeBool:
		if _, err := strconv.ParseBool(raw); err != nil {
			return err
		}
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64, ir.TypeFixed, ir.TypeTimestamp, ir.TypeDuration:
		if _, err := strconv.ParseInt(raw, 10, intBitSize(rt.Kind)); err != nil {
			return err
		}
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		if _, err := strconv.ParseUint(raw, 10, uintBitSize(rt.Kind)); err != nil {
			return err
		}
	case ir.TypeFloat64:
		fv, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return err
		}
		if rt.Float != nil {
			if rt.Float.NaN == ir.NaNReject && math.IsNaN(fv) {
				return fmt.Errorf("NaN rejected by float64 policy")
			}
			if rt.Float.Inf == ir.InfReject && math.IsInf(fv, 0) {
				return fmt.Errorf("Inf rejected by float64 policy")
			}
		}
	default:
		if !json.Valid([]byte(raw)) {
			return fmt.Errorf("expected valid JSON default for %s", rt.Kind)
		}
	}
	return nil
}

func resolveType(prog *ir.Program, t *ir.Type) *ir.Type {
	seen := map[string]bool{}
	for t != nil && t.Kind == ir.TypeNamed && !seen[t.Name] {
		seen[t.Name] = true
		td := prog.LookupType(t.Name)
		if td == nil || td.Body == nil || td.Opaque {
			break
		}
		t = td.Body
	}
	return t
}

func resolveRecordType(prog *ir.Program, t *ir.Type) *ir.Type {
	rt := resolveType(prog, t)
	if rt != nil && rt.Kind == ir.TypeRecord {
		return rt
	}
	return nil
}

func recordHasField(rec *ir.Type, name string) bool {
	if rec == nil || rec.Kind != ir.TypeRecord {
		return false
	}
	for _, f := range rec.Fields {
		if f.Name == name || (f.JsonName != "" && f.JsonName == name) {
			return true
		}
	}
	return false
}

func lookupRouteInService(svc *ir.ServiceSpec, routeRef string) *ir.RouteSpec {
	if svc == nil {
		return nil
	}
	trimmed := strings.TrimPrefix(routeRef, svc.Name+".")
	for i := range svc.Routes {
		if svc.Routes[i].Name == routeRef || svc.Routes[i].Name == trimmed {
			return &svc.Routes[i]
		}
	}
	return nil
}

func typesStructurallyMatch(prog *ir.Program, a, b *ir.Type) bool {
	if ir.EqualType(a, b) {
		return true
	}
	return ir.EqualType(resolveType(prog, a), resolveType(prog, b))
}

func detectVersionCycle(adj map[string][]string) (string, bool) {
	// 0 = unvisited, 1 = visiting, 2 = visited
	state := make(map[string]int, len(adj))
	nodes := make([]string, 0, len(adj))
	for k := range adj {
		nodes = append(nodes, k)
	}
	slices.Sort(nodes)
	var dfs func(u string) (string, bool)
	dfs = func(u string) (string, bool) {
		state[u] = 1
		nexts := append([]string(nil), adj[u]...)
		slices.Sort(nexts)
		for _, v := range nexts {
			if state[v] == 1 {
				return v, true
			}
			if state[v] == 0 {
				if cyc, ok := dfs(v); ok {
					return cyc, true
				}
			}
		}
		state[u] = 2
		return "", false
	}
	for _, n := range nodes {
		if state[n] == 0 {
			if cyc, ok := dfs(n); ok {
				return cyc, true
			}
		}
	}
	return "", false
}

func bfsReachable(start string, adj map[string][]string) map[string]bool {
	visited := map[string]bool{start: true}
	queue := []string{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, nxt := range adj[cur] {
			if !visited[nxt] {
				visited[nxt] = true
				queue = append(queue, nxt)
			}
		}
	}
	return visited
}

func isQueryBindableScalar(prog *ir.Program, t *ir.Type) bool {
	rt := resolveType(prog, t)
	if rt == nil {
		return false
	}
	if rt.Kind == ir.TypeOption {
		rt = resolveType(prog, rt.Elem)
		if rt == nil {
			return false
		}
	}
	switch rt.Kind {
	case ir.TypeUtf8, ir.TypeBool,
		ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64,
		ir.TypeFixed, ir.TypeTimestamp, ir.TypeDuration, ir.TypeFloat64:
		return true
	default:
		return false
	}
}

func isWorkflowStateFunc(prog *ir.Program, fn *ir.FuncDecl, stateType *ir.Type) bool {
	if fn == nil || stateType == nil || len(fn.Params) != 1 {
		return false
	}
	if !typesStructurallyMatch(prog, fn.Params[0].Type, stateType) {
		return false
	}
	if typesStructurallyMatch(prog, fn.Return, stateType) {
		return true
	}
	if rr := resolveType(prog, fn.Return); rr != nil && rr.Kind == ir.TypeResult && typesStructurallyMatch(prog, rr.Elem, stateType) {
		return true
	}
	return false
}

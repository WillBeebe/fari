package profiles

import (
	"slices"
	"strings"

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
		if st.Version == "" {
			diags.Add(ir.NewDiag(ir.ErrKind, st.Span, "store %q requires non-empty schema version", st.Name))
		}
		if len(st.Entities) == 0 {
			diags.Add(ir.NewDiag(ir.ErrBound, st.Span, "store %q requires at least one entity", st.Name))
		}
		seenEntities := make(map[string]ir.EntitySpec, len(st.Entities))
		for _, ent := range st.Entities {
			if ent.Name == "" {
				diags.Add(ir.NewDiag(ir.ErrKind, ent.Span, "store %q entity requires non-empty name", st.Name))
				continue
			}
			if _, dup := seenEntities[ent.Name]; dup {
				diags.Add(ir.NewDiag(ir.ErrKind, ent.Span, "duplicate entity %q in store %q", ent.Name, st.Name))
				continue
			}
			seenEntities[ent.Name] = ent
			if ent.KeyType == nil || ent.ValueType == nil {
				diags.Add(ir.NewDiag(ir.ErrType, ent.Span, "store %q entity %q requires both KeyType and ValueType", st.Name, ent.Name))
				continue
			}
			if ok, reason := ir.IsSerializable(prog, ent.KeyType); !ok {
				diags.Add(ir.NewDiag(ir.ErrSerializable, ent.Span, "store %q entity %q key not serializable: %s", st.Name, ent.Name, reason))
			}
			if ok, reason := ir.IsSerializable(prog, ent.ValueType); !ok {
				diags.Add(ir.NewDiag(ir.ErrSerializable, ent.Span, "store %q entity %q value not serializable: %s", st.Name, ent.Name, reason))
			}
			valRec := resolveRecordType(prog, ent.ValueType)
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
			if len(tx.Reads) == 0 && len(tx.Writes) == 0 {
				diags.Add(ir.NewDiag(ir.ErrBound, tx.Span, "store transaction %s.%s must declare at least one read or write entity", st.Name, tx.Name))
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
		if svc.Version == "" {
			diags.Add(ir.NewDiag(ir.ErrKind, svc.Span, "service %q requires non-empty version", svc.Name))
		}
		if len(svc.Routes) == 0 {
			diags.Add(ir.NewDiag(ir.ErrBound, svc.Span, "service %q requires at least one route", svc.Name))
		}
		seenRouteNames := make(map[string]ir.Span, len(svc.Routes))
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
			if r.Path == "" {
				diags.Add(ir.NewDiag(ir.ErrProtocol, r.Span, "route %s.%s requires non-empty path", svc.Name, r.Name))
			} else if r.Method != "RPC" && !strings.HasPrefix(r.Path, "/") {
				diags.Add(ir.NewDiag(ir.ErrProtocol, r.Span, "HTTP route %s.%s path %q must start with '/'", svc.Name, r.Name, r.Path))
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
			if r.IdempotencyKeyExpr != "" && r.InputType != nil {
				inRec := resolveRecordType(prog, r.InputType)
				fieldName := strings.TrimPrefix(r.IdempotencyKeyExpr, "input.")
				if inRec != nil && !recordHasField(inRec, fieldName) {
					diags.Add(ir.NewDiag(ir.ErrScope, r.Span, "route %s.%s idempotency_key_expr %q does not match any field of %s", svc.Name, r.Name, r.IdempotencyKeyExpr, r.InputType))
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
			for _, st := range wf.Steps {
				if st.Name == "" {
					diags.Add(ir.NewDiag(ir.ErrKind, st.Span, "workflow %q step requires non-empty name", wf.Name))
					continue
				}
				if prev, dup := seenSteps[st.Name]; dup {
					diags.Add(ir.NewDiag(ir.ErrKind, st.Span, "duplicate step %q in workflow %q", st.Name, wf.Name).WithRelated(prev, "previously declared here"))
				}
				seenSteps[st.Name] = st.Span
				if st.Fn == "" {
					diags.Add(ir.NewDiag(ir.ErrScope, st.Span, "workflow %q step %q requires non-empty Fn", wf.Name, st.Name))
				}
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
			outAdj := make(map[string][]string)
			seenTrans := make(map[string]bool)
			for _, tr := range pr.Transitions {
				if tr.From == "" || tr.To == "" || tr.MessageName == "" {
					diags.Add(ir.NewDiag(ir.ErrProtocol, tr.Span, "protocol %q transition requires non-empty From, To, and MessageName", pr.Name))
					continue
				}
				if tr.Sender == tr.Receiver {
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
			// Verify all terminals are reachable from InitialState.
			reachable := bfsReachable(pr.InitialState, outAdj)
			for _, term := range pr.Terminals {
				if term != "" && !reachable[term] {
					diags.Add(ir.NewDiag(ir.ErrProtocol, pr.Span, "protocol %q terminal state %q is unreachable from initial state %q", pr.Name, term, pr.InitialState))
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
			if len(cli.Commands) == 0 {
				diags.Add(ir.NewDiag(ir.ErrBound, cli.Span, "CLI %q requires at least one command", cli.Name))
			}
			seenCmds := make(map[string]ir.Span, len(cli.Commands))
			for _, cmd := range cli.Commands {
				if cmd.Name == "" {
					diags.Add(ir.NewDiag(ir.ErrKind, cmd.Span, "CLI %q command requires non-empty name", cli.Name))
					continue
				}
				if prev, dup := seenCmds[cmd.Name]; dup {
					diags.Add(ir.NewDiag(ir.ErrKind, cmd.Span, "duplicate command %q in CLI %q", cmd.Name, cli.Name).WithRelated(prev, "previously declared here"))
				}
				seenCmds[cmd.Name] = cmd.Span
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
				seenOptional := false
				for _, arg := range cmd.Args {
					if arg.Name == "" || seenArgs[arg.Name] {
						diags.Add(ir.NewDiag(ir.ErrKind, arg.Span, "invalid or duplicate arg %q in CLI %q command %q", arg.Name, cli.Name, cmd.Name))
					}
					seenArgs[arg.Name] = true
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
					seenFlags[fl.Name] = true
					if fl.Short != "" {
						if len(fl.Short) != 1 || seenShorts[fl.Short] {
							diags.Add(ir.NewDiag(ir.ErrKind, fl.Span, "invalid or duplicate short flag %q in CLI %q command %q", fl.Short, cli.Name, cmd.Name))
						}
						seenShorts[fl.Short] = true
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
			for _, ep := range cl.Endpoints {
				if ep.Name == "" {
					diags.Add(ir.NewDiag(ir.ErrKind, ep.Span, "client %q endpoint requires non-empty name", cl.Name))
					continue
				}
				if prev, dup := seenEPs[ep.Name]; dup {
					diags.Add(ir.NewDiag(ir.ErrKind, ep.Span, "duplicate endpoint %q in client %q", ep.Name, cl.Name).WithRelated(prev, "previously declared here"))
				}
				seenEPs[ep.Name] = ep.Span
				rt := lookupRouteInService(targetSvc, ep.RouteRef)
				if rt == nil {
					diags.Add(ir.NewDiag(ir.ErrScope, ep.Span, "client %q endpoint %q references unknown route %q in service %q", cl.Name, ep.Name, ep.RouteRef, targetSvc.Name))
					continue
				}
				if ep.InputType != nil && rt.InputType != nil && !typesStructurallyMatch(prog, ep.InputType, rt.InputType) {
					diags.Add(ir.NewDiag(ir.ErrType, ep.Span, "client %q endpoint %q input type mismatches route %q", cl.Name, ep.Name, rt.Name).
						WithExpectedInferred(rt.InputType.String(), ep.InputType.String()))
				}
				if ep.OutputType != nil && rt.OutputType != nil && !typesStructurallyMatch(prog, ep.OutputType, rt.OutputType) {
					diags.Add(ir.NewDiag(ir.ErrType, ep.Span, "client %q endpoint %q output type mismatches route %q", cl.Name, ep.Name, rt.Name).
						WithExpectedInferred(rt.OutputType.String(), ep.OutputType.String()))
				}
				if ep.ErrorType != nil && rt.ErrorType != nil && !typesStructurallyMatch(prog, ep.ErrorType, rt.ErrorType) {
					diags.Add(ir.NewDiag(ir.ErrType, ep.Span, "client %q endpoint %q error type mismatches route %q", cl.Name, ep.Name, rt.Name).
						WithExpectedInferred(rt.ErrorType.String(), ep.ErrorType.String()))
				}
				// Safe retry check: retrying non-idempotent POST/PATCH/RPC without an idempotency key is rejected.
				if ep.Retry.MaxAttempts > 1 {
					if !ep.Retry.IdempotentOnly {
						diags.Add(ir.NewDiag(ir.ErrRetry, ep.Span, "client %q endpoint %q retries require IdempotentOnly=true", cl.Name, ep.Name))
					}
					if (rt.Method == "POST" || rt.Method == "PATCH" || rt.Method == "RPC") && rt.IdempotencyKeyExpr == "" {
						diags.Add(ir.NewDiag(ir.ErrRetry, ep.Span, "client %q endpoint %q cannot auto-retry %s route %q without IdempotencyKeyExpr", cl.Name, ep.Name, rt.Method, rt.Name))
					}
				}
			}
		}
	}

	return diags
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

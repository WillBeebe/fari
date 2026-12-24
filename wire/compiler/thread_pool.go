package compiler

import (
	"github.com/WillBeebe/fari/wire/compiler/internal/actorpolicy"
	"github.com/WillBeebe/fari/wire/limits"
)

type threadPool struct {
	line    int
	name    string
	threads int
}

func (c *compiler) parseSpawnOptions(l line, rest []string, usage string, lim *limits.Limits, a *actorSpawn) error {
	consumeOpt := func(kw string) (string, bool) {
		if len(rest) >= 2 && rest[0] == kw {
			v := rest[1]
			rest = rest[2:]
			return v, true
		}
		return "", false
	}
	if v, ok := consumeOpt("as"); ok {
		if !isIdent(v) {
			return l.err("%s", usage)
		}
		a.role = v
	}
	if v, ok := consumeOpt("threads"); ok {
		n, err := bound(l, v, lim.Actors)
		if err != nil {
			return err
		}
		a.threads = n
	}
	for _, dst := range []struct {
		kw  string
		ptr *string
	}{{"in", &a.threadPool}, {"under", &a.supervisor}} {
		if v, ok := consumeOpt(dst.kw); ok {
			if !isIdent(v) || (c.version >= 2 && c.actorReserved(v)) {
				return l.err("%s", usage)
			}
			*dst.ptr = v
		}
	}
	if len(rest) != 0 {
		return l.err("%s", usage)
	}
	return nil
}

func (st *actorState) addThreadPool(inBranch bool, l line, f []string) error {
	var f1, f2, f3 string
	if len(f) > 1 {
		f1 = f[1]
	}
	if len(f) > 2 {
		f2 = f[2]
	}
	if len(f) > 3 {
		f3 = f[3]
	}
	maxActors := st.c.actorLimits().Actors
	res, err := actorpolicy.TryCheckThreadPoolDecl(inBranch, len(st.p.spawns) != 0, uint64(len(f)), isIdent(f1), f2 == "threads", st.c.version >= 2, st.c.actorReserved(f1), f3, st.threadPools[f1] > 0, st.supervisors[f1], int64(st.totalThreads), int64(maxActors))
	if err != nil {
		return l.err("expected pool NAME threads N")
	}
	if !res.Ok {
		return actErrFromParts(l, res.ErrParts, f1)
	}
	tp := threadPool{line: l.num, name: f1, threads: int(res.Val)}
	if st.threadPools == nil {
		st.threadPools = map[string]int{}
	}
	st.threadPools[tp.name] = tp.threads
	st.totalThreads += tp.threads
	st.p.threadPools = append(st.p.threadPools, tp)
	return nil
}

func (st *actorState) checkSpawnThreads(l line, a actorSpawn) error {
	r, err := actorpolicy.TryCheckSpawnThreads(a.threadPool != "", int64(st.threadPools[a.threadPool]), int64(a.threads), int64(a.poolSize), int64(st.totalThreads), int64(st.lim.Actors))
	if err != nil {
		return l.err("%v", err)
	}
	switch r.ErrCode {
	case 1:
		return l.err("unknown thread pool %q", a.threadPool)
	case 2:
		return l.err("actor %q threads (%d) exceed pool %q size (%d)", a.name, a.threads, a.threadPool, st.threadPools[a.threadPool])
	case 3:
		return l.err("at most %d worker threads", st.lim.Actors)
	}
	st.totalThreads += int(r.AddTotal)
	if a.threads > 1 && st.threadedRole[a.role] == "" {
		if st.threadedRole == nil {
			st.threadedRole = map[string]string{}
		}
		st.threadedRole[a.role] = a.name
	}
	return nil
}

func usesPrevious(r *reaction) bool {
	if r == nil {
		return false
	}
	if r.value.ref == "previous" || r.left == "previous" || r.right == "previous" {
		return true
	}
	if condUsesIdent(r.cond, "previous") {
		return true
	}
	return usesPrevious(r.yes) || usesPrevious(r.no)
}

func condUsesIdent(cd *cond, target string) bool {
	if cd == nil {
		return false
	}
	return exprUsesIdent(cd.left, target) ||
		exprUsesIdent(cd.right, target) ||
		exprUsesIdent(cd.lo, target) ||
		exprUsesIdent(cd.hi, target) ||
		condUsesIdent(cd.a, target) ||
		condUsesIdent(cd.b, target)
}

func exprUsesIdent(e *expr, target string) bool {
	if e == nil {
		return false
	}
	if e.kind == exprIdent && e.name == target {
		return true
	}
	if exprUsesIdent(e.left, target) || exprUsesIdent(e.right, target) {
		return true
	}
	for _, arg := range e.args {
		if exprUsesIdent(arg, target) {
			return true
		}
	}
	for _, sc := range e.scores {
		if exprUsesIdent(sc, target) {
			return true
		}
	}
	return condUsesIdent(e.preferCond, target)
}

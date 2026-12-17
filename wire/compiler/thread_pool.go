package compiler

import (
	"slices"

	"github.com/WillBeebe/fari/wire/limits"
)

type threadPool struct {
	line    int
	name    string
	threads int
}

func (c *compiler) parseThreadPool(l line, f []string) (threadPool, error) {
	if len(f) != 4 || !identifier.MatchString(f[1]) || f[2] != "threads" {
		return threadPool{}, l.err("expected pool NAME threads N")
	}
	if c.version >= 2 && c.actorReserved(f[1]) {
		return threadPool{}, l.err("reserved thread pool name %q", f[1])
	}
	n, err := bound(l, f[3], c.actorLimits().Actors)
	if err != nil {
		return threadPool{}, err
	}
	return threadPool{line: l.num, name: f[1], threads: n}, nil
}

func (c *compiler) parseSpawnOptions(l line, rest []string, usage string, lim limits.Limits, a *actorSpawn) error {
	if len(rest) >= 2 && rest[0] == "as" {
		if !identifier.MatchString(rest[1]) {
			return l.err("%s", usage)
		}
		a.role = rest[1]
		rest = rest[2:]
	}
	if len(rest) >= 2 && rest[0] == "threads" {
		n, err := bound(l, rest[1], lim.Actors)
		if err != nil {
			return err
		}
		a.threads = n
		rest = rest[2:]
	}
	if len(rest) >= 2 && rest[0] == "in" {
		if !identifier.MatchString(rest[1]) || (c.version >= 2 && c.actorReserved(rest[1])) {
			return l.err("%s", usage)
		}
		a.threadPool = rest[1]
		rest = rest[2:]
	}
	if len(rest) >= 2 && rest[0] == "under" {
		if !identifier.MatchString(rest[1]) || (c.version >= 2 && c.actorReserved(rest[1])) {
			return l.err("%s", usage)
		}
		a.supervisor = rest[1]
		rest = rest[2:]
	}
	if len(rest) != 0 {
		return l.err("%s", usage)
	}
	return nil
}

func (st *actorState) addThreadPool(inBranch bool, l line, f []string) error {
	if inBranch || len(st.p.spawns) != 0 {
		return l.err("declare thread pools before spawning actors")
	}
	tp, err := st.c.parseThreadPool(l, f)
	if err != nil {
		return err
	}
	if st.threadPools[tp.name] > 0 {
		return l.err("duplicate thread pool %q", tp.name)
	}
	if st.supervisors[tp.name] {
		return l.err("thread pool %q conflicts with supervisor", tp.name)
	}
	if tp.threads > st.lim.Actors-st.totalThreads {
		return l.err("at most %d worker threads", st.lim.Actors)
	}
	st.threadPools[tp.name] = tp.threads
	st.totalThreads += tp.threads
	st.p.threadPools = append(st.p.threadPools, tp)
	return nil
}

func (st *actorState) checkSpawnThreads(l line, a actorSpawn) error {
	if a.threadPool != "" {
		size := st.threadPools[a.threadPool]
		if size == 0 {
			return l.err("unknown thread pool %q", a.threadPool)
		}
		if a.threads > size {
			return l.err("actor %q threads (%d) exceed pool %q size (%d)", a.name, a.threads, a.threadPool, size)
		}
	} else {
		count := 1
		if a.poolSize > 0 {
			count = a.poolSize
		}
		if a.threads > (st.lim.Actors-st.totalThreads)/count {
			return l.err("at most %d worker threads", st.lim.Actors)
		}
		st.totalThreads += count * a.threads
	}
	if a.threads > 1 && st.threadedRole[a.role] == "" {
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
	if r.cond != nil {
		var refs []string
		collectCondRefs(r.cond, &refs)
		if slices.Contains(refs, "previous") {
			return true
		}
	}
	return usesPrevious(r.yes) || usesPrevious(r.no)
}

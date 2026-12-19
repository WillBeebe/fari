// Safe surface for the generated program. Only startup receives a Script.
// Every event handler gets owned data and may run on a separate worker.
#[allow(unused_imports)]
use actor_runtime::{run, run_v2, Script};

#[allow(dead_code)]
struct Incoming {
    role: String,
    kind: String,
    from: String,
    to: String,
    tokens: Vec<u16>,
    observation: Vec<u16>,
    decision: Vec<u16>,
    previous: Vec<u16>,
    confidence: f64,
    index: i32,
}

struct Reply {
    kind: String,
    tokens: Vec<u16>,
    line: i32,
}

mod actor_runtime {
    use super::Incoming;
    use std::ffi::{c_char, c_int, CString};
    use std::marker::PhantomData;
    use std::mem::size_of;
    use std::sync::atomic::{AtomicI32, Ordering};

    const V0_FRAME: usize = 256;
    const V1_FRAME: usize = 4096;

    #[derive(Clone, Copy)]
    struct Limits {
        version: c_int,
        frame: usize,
        max_symbol: u16,
    }

    impl Limits {
        const fn v0() -> Self {
            Self { version: 0, frame: V0_FRAME, max_symbol: 15 }
        }

        const fn v1() -> Self {
            Self { version: 1, frame: V1_FRAME, max_symbol: 15 }
        }

        const fn for_version(version: c_int) -> Self {
            match version {
                1 => Self::v1(),
                2 => Self { version: 2, max_symbol: 63, ..Self::v1() },
                _ => Self::v0(),
            }
        }
    }

    static ACTIVE_VERSION: AtomicI32 = AtomicI32::new(0);

    struct VersionGuard(i32);

    impl VersionGuard {
        fn enter(version: c_int) -> Self {
            Self(ACTIVE_VERSION.swap(version as i32, Ordering::SeqCst))
        }
    }

    impl Drop for VersionGuard {
        fn drop(&mut self) {
            ACTIVE_VERSION.store(self.0, Ordering::SeqCst);
        }
    }

    // Mirror the pointer-free v0 records and pointer+length v2 records in
    // cmd/farirt/actors.go. The bridge checks struct sizes before callbacks.
    #[repr(C)]
    #[allow(dead_code)]
    struct Input {
        confidence: f64,
        count: c_int,
        observations: c_int,
        decisions: c_int,
        previous_count: c_int,
        tokens: [u16; V0_FRAME],
        observation: [u16; 15],
        decision: [u16; 15],
        previous: [u16; V0_FRAME],
        role: [u8; 65],
        kind: [u8; 6],
        from: [u8; 65],
        to: [u8; 65],
    }

    #[repr(C)]
    #[allow(dead_code)]
    struct Output {
        line: c_int,
        count: c_int,
        tokens: [u16; V0_FRAME],
        kind: [u8; 6],
    }

    #[repr(C)]
    #[allow(dead_code)]
    struct InputV2 {
        confidence: f64,
        count: c_int,
        observations: c_int,
        decisions: c_int,
        previous_count: c_int,
        index: c_int,
        tokens: *const u16,
        previous: *const u16,
        observation: [u16; 15],
        decision: [u16; 15],
        role: [u8; 65],
        kind: [u8; 6],
        from: [u8; 65],
        to: [u8; 65],
    }

    #[repr(C)]
    #[allow(dead_code)]
    struct OutputV2 {
        line: c_int,
        count: c_int,
        cap: c_int,
        tokens: *mut u16,
        kind: [u8; 6],
    }

    #[cfg_attr(target_os = "macos", link(name = "CoreFoundation", kind = "framework"))]
    #[cfg_attr(target_os = "macos", link(name = "Security", kind = "framework"))]
    #[allow(dead_code)]
    extern "C" {
        fn FariActors(
            argc: c_int,
            argv: *const *const c_char,
            digest: *const c_char,
            memory: *const c_char,
            retain: c_int,
            start: unsafe extern "C" fn(usize) -> c_int,
            receive: unsafe extern "C" fn(*const Input, *mut Output) -> c_int,
            input_size: usize,
            output_size: usize,
        ) -> c_int;
        fn FariActorsV2(
            argc: c_int,
            argv: *const *const c_char,
            digest: *const c_char,
            memory: *const c_char,
            retain: c_int,
            version: c_int,
            start: unsafe extern "C" fn(usize) -> c_int,
            receive: unsafe extern "C" fn(*const InputV2, *mut OutputV2) -> c_int,
            input_size: usize,
            output_size: usize,
        ) -> c_int;
        fn FariActorSetSource(handle: usize, data: *const c_char, size: usize) -> c_int;
        fn FariActorControl(
            handle: usize,
            op: *const c_char,
            name: *const c_char,
            arg: *const c_char,
            limit: c_int,
        ) -> c_int;
        fn FariActorSpawn(handle: usize, name: *const c_char, role: *const c_char) -> c_int;
        fn FariActorSpawnPool(
            handle: usize,
            name: *const c_char,
            count: c_int,
            role: *const c_char,
        ) -> c_int;
        fn FariActorSend(
            handle: usize,
            from: *const c_char,
            to: *const c_char,
            ticket: *const c_char,
            kind: *const c_char,
            source: *const c_char,
            tokens: *const u16,
            count: c_int,
        ) -> c_int;
        fn FariActorSendGroup(
            handle: usize,
            from: *const c_char,
            to_pool: *const c_char,
            ticket: *const c_char,
            kind: *const c_char,
            source: *const c_char,
            tokens: *const u16,
            count: c_int,
        ) -> c_int;
        fn FariActorWait(handle: usize, ticket: *const c_char, dst: *mut u16) -> c_int;
        fn FariActorWaitV2(
            handle: usize,
            ticket: *const c_char,
            dst: *mut u16,
            dst_cap: c_int,
        ) -> c_int;
        fn FariActorAwaitGroup(
            handle: usize,
            ticket: *const c_char,
            mode: *const c_char,
            within_ms: i64,
            target: *const u16,
            target_count: c_int,
            dst: *mut u16,
            dst_cap: c_int,
        ) -> c_int;
        fn FariActorTally(handle: usize, ticket: *const c_char, within_ms: i64) -> c_int;
        fn FariActorTallyQuery(
            handle: usize,
            ticket: *const c_char,
            op: *const c_char,
            word: *const u16,
            word_count: c_int,
            threshold: u64,
        ) -> i64;
        fn FariActorReplied(handle: usize, ticket: *const c_char) -> c_int;
        fn FariActorMembers(handle: usize, ticket: *const c_char) -> c_int;
    }

    // Empty Rust slices may carry a non-null dangling sentinel. Go expects
    // a genuine address or null even when the corresponding length is zero.
    fn data<T>(slice: &[T]) -> *const T {
        if slice.is_empty() {
            std::ptr::null()
        } else {
            slice.as_ptr()
        }
    }

    #[allow(dead_code)]
    pub(super) fn run(digest: &str, memory: &str, retain: i32) {
        let args: Vec<_> = std::env::args_os()
            .skip(1)
            .map(|s| CString::new(s.as_encoded_bytes()).expect("NUL in argument"))
            .collect();
        let argv: Vec<_> = args.iter().map(|s| s.as_ptr()).collect();
        let argc = c_int::try_from(argv.len()).expect("too many arguments");
        let digest = CString::new(digest).expect("invalid source digest");
        let memory = CString::new(memory).expect("invalid memory name");
        let _guard = VersionGuard::enter(0);
        // SAFETY: argv and strings live through the synchronous execution.
        // Workers call only dispatch, and the runtime joins them before return.
        let status = unsafe {
            FariActors(
                argc,
                data(&argv),
                digest.as_ptr(),
                memory.as_ptr(),
                retain,
                start,
                dispatch,
                size_of::<Input>(),
                size_of::<Output>(),
            )
        };
        if status != 0 {
            std::process::exit(1);
        }
    }

    #[allow(dead_code)]
    pub(super) fn run_v2(digest: &str, memory: &str, retain: i32, version: c_int) {
        assert!((0..=2).contains(&version), "unsupported actor ABI version");
        let args: Vec<_> = std::env::args_os()
            .skip(1)
            .map(|s| CString::new(s.as_encoded_bytes()).expect("NUL in argument"))
            .collect();
        let argv: Vec<_> = args.iter().map(|s| s.as_ptr()).collect();
        let argc = c_int::try_from(argv.len()).expect("too many arguments");
        let digest = CString::new(digest).expect("invalid source digest");
        let memory = CString::new(memory).expect("invalid memory name");
        let _guard = VersionGuard::enter(version);
        // SAFETY: argv and strings live through the synchronous execution.
        // Workers call dispatch_v2 with C-heap symbol buffers, joined before return.
        let status = unsafe {
            FariActorsV2(
                argc,
                data(&argv),
                digest.as_ptr(),
                memory.as_ptr(),
                retain,
                version,
                start,
                dispatch_v2,
                size_of::<InputV2>(),
                size_of::<OutputV2>(),
            )
        };
        if status != 0 {
            std::process::exit(1);
        }
    }

    fn string(s: &str) -> Result<CString, ()> {
        CString::new(s).map_err(|_| ())
    }

    fn words(src: &[u16], count: c_int, max_symbol: u16) -> Result<Vec<u16>, ()> {
        let n = usize::try_from(count).map_err(|_| ())?;
        let values = src.get(..n).ok_or(())?;
        if values.iter().any(|&v| v > max_symbol) {
            return Err(());
        }
        Ok(values.to_vec())
    }

    #[allow(dead_code)]
    unsafe fn raw_words(
        ptr: *const u16,
        count: c_int,
        max_count: usize,
        max_symbol: u16,
    ) -> Result<Vec<u16>, ()> {
        let n = usize::try_from(count).map_err(|_| ())?;
        if n == 0 {
            return Ok(Vec::new());
        }
        if n > max_count || ptr.is_null() {
            return Err(());
        }
        // SAFETY: Go bridge guarantees `n` initialized elements while synchronous dispatch runs.
        let values = std::slice::from_raw_parts(ptr, n);
        if values.iter().any(|&v| v > max_symbol) {
            return Err(());
        }
        Ok(values.to_vec())
    }

    fn text(src: &[u8]) -> Result<String, ()> {
        let end = src.iter().position(|&v| v == 0).ok_or(())?;
        if end == 0 || !src[..end].is_ascii() {
            return Err(());
        }
        String::from_utf8(src[..end].to_vec()).map_err(|_| ())
    }

    // Neither Send nor Sync. Generated code can only borrow this during start.
    pub(super) struct Script(usize, Limits, PhantomData<*mut ()>);

    #[allow(dead_code)]
    impl Script {
        pub(super) fn set_source(&self, source: &[u8]) -> Result<(), ()> {
            // SAFETY: the bridge copies the entire slice during this call.
            let status = unsafe {
                FariActorSetSource(self.0, source.as_ptr().cast(), source.len())
            };
            if status == 0 {
                Ok(())
            } else {
                Err(())
            }
        }

        pub(super) fn control(
            &self,
            op: &str,
            name: &str,
            arg: &str,
            limit: i32,
        ) -> Result<(), ()> {
            let op = string(op)?;
            let name = string(name)?;
            let arg = string(arg)?;
            // SAFETY: control is confined to startup. Go copies every
            // string before storing a rule or changing actor state.
            let status = unsafe {
                FariActorControl(self.0, op.as_ptr(), name.as_ptr(), arg.as_ptr(), limit)
            };
            if status == 0 {
                Ok(())
            } else {
                Err(())
            }
        }

        pub(super) fn spawn(&self, name: &str, role: &str) -> Result<(), ()> {
            let name = string(name)?;
            let role = string(role)?;
            // SAFETY: the bridge reads these strings during this call only.
            let status = unsafe { FariActorSpawn(self.0, name.as_ptr(), role.as_ptr()) };
            if status == 0 {
                Ok(())
            } else {
                Err(())
            }
        }

        pub(super) fn spawn_pool(&self, name: &str, count: i32, role: &str) -> Result<(), ()> {
            let name = string(name)?;
            let role = string(role)?;
            // SAFETY: Go copies name/role during this synchronous call.
            let status = unsafe { FariActorSpawnPool(self.0, name.as_ptr(), count, role.as_ptr()) };
            if status == 0 {
                Ok(())
            } else {
                Err(())
            }
        }

        pub(super) fn send(
            &self,
            from: &str,
            to: &str,
            ticket: &str,
            kind: &str,
            source: &str,
            tokens: &[u16],
        ) -> Result<(), ()> {
            if tokens.len() > self.1.frame || tokens.iter().any(|&v| v > self.1.max_symbol) {
                return Err(());
            }
            let from = string(from)?;
            let to = string(to)?;
            let ticket = string(ticket)?;
            let kind = string(kind)?;
            let source = string(source)?;
            // SAFETY: Go copies the strings and symbols before enqueueing.
            let status = unsafe {
                FariActorSend(
                    self.0,
                    from.as_ptr(),
                    to.as_ptr(),
                    ticket.as_ptr(),
                    kind.as_ptr(),
                    source.as_ptr(),
                    data(tokens),
                    tokens.len() as c_int,
                )
            };
            if status == 0 {
                Ok(())
            } else {
                Err(())
            }
        }

        pub(super) fn send_group(
            &self,
            from: &str,
            to_pool: &str,
            ticket: &str,
            kind: &str,
            source: &str,
            tokens: &[u16],
        ) -> Result<(), ()> {
            if tokens.len() > self.1.frame || tokens.iter().any(|&v| v > self.1.max_symbol) {
                return Err(());
            }
            let from = string(from)?;
            let to_pool = string(to_pool)?;
            let ticket = string(ticket)?;
            let kind = string(kind)?;
            let source = string(source)?;
            // SAFETY: Go copies strings and symbols during this synchronous call.
            let status = unsafe {
                FariActorSendGroup(
                    self.0,
                    from.as_ptr(),
                    to_pool.as_ptr(),
                    ticket.as_ptr(),
                    kind.as_ptr(),
                    source.as_ptr(),
                    data(tokens),
                    tokens.len() as c_int,
                )
            };
            if status == 0 {
                Ok(())
            } else {
                Err(())
            }
        }

        pub(super) fn wait(&self, ticket: &str) -> Result<Vec<u16>, ()> {
            let ticket = string(ticket)?;
            let mut dst = vec![0u16; self.1.frame];
            // SAFETY: Go borrows the ticket and writes up to dst.len() symbols
            // into this exclusive, initialized heap buffer before return.
            let n = unsafe {
                if self.1.version == 0 {
                    FariActorWait(self.0, ticket.as_ptr(), dst.as_mut_ptr())
                } else {
                    FariActorWaitV2(self.0, ticket.as_ptr(), dst.as_mut_ptr(), dst.len() as c_int)
                }
            };
            words(&dst, n, self.1.max_symbol)
        }

        pub(super) fn await_group_all(&self, ticket: &str, within_ms: i64) -> Result<Vec<u16>, ()> {
            let ticket = string(ticket)?;
            let mode = string("all")?;
            let mut dst = vec![0u16; self.1.frame];
            let n = unsafe {
                FariActorAwaitGroup(
                    self.0, ticket.as_ptr(), mode.as_ptr(), within_ms,
                    std::ptr::null(), 0, dst.as_mut_ptr(), dst.len() as c_int,
                )
            };
            words(&dst, n, self.1.max_symbol)
        }

        pub(super) fn await_group_any(&self, ticket: &str, within_ms: i64) -> Result<Vec<u16>, ()> {
            let ticket = string(ticket)?;
            let mode = string("any")?;
            let mut dst = vec![0u16; self.1.frame];
            let n = unsafe {
                FariActorAwaitGroup(
                    self.0, ticket.as_ptr(), mode.as_ptr(), within_ms,
                    std::ptr::null(), 0, dst.as_mut_ptr(), dst.len() as c_int,
                )
            };
            words(&dst, n, self.1.max_symbol)
        }

        pub(super) fn await_group_count(
            &self, ticket: &str, target: &[u16], within_ms: i64,
        ) -> Result<i32, ()> {
            if target.len() > self.1.frame || target.iter().any(|&v| v > self.1.max_symbol) {
                return Err(());
            }
            let ticket = string(ticket)?;
            let mode = string("count")?;
            let n = unsafe {
                FariActorAwaitGroup(
                    self.0, ticket.as_ptr(), mode.as_ptr(), within_ms,
                    data(target), target.len() as c_int, std::ptr::null_mut(), 0,
                )
            };
            if n < 0 { Err(()) } else { Ok(n) }
        }

        pub(super) fn tally(&self, ticket: &str, within_ms: i64) -> Result<i32, ()> {
            let ticket = string(ticket)?;
            let n = unsafe { FariActorTally(self.0, ticket.as_ptr(), within_ms) };
            if n < 0 { Err(()) } else { Ok(n) }
        }

        pub(super) fn tally_query(
            &self, ticket: &str, op: &str, word: &[u16], threshold: u64,
        ) -> Result<i64, ()> {
            if word.len() > self.1.frame || word.iter().any(|&v| v > self.1.max_symbol) {
                return Err(());
            }
            let ticket = string(ticket)?;
            let op = string(op)?;
            let n = unsafe {
                FariActorTallyQuery(
                    self.0, ticket.as_ptr(), op.as_ptr(),
                    data(word), word.len() as c_int, threshold,
                )
            };
            if n < 0 { Err(()) } else { Ok(n) }
        }

        pub(super) fn replied(&self, ticket: &str) -> Result<i32, ()> {
            let ticket = string(ticket)?;
            let n = unsafe { FariActorReplied(self.0, ticket.as_ptr()) };
            if n < 0 { Err(()) } else { Ok(n) }
        }

        pub(super) fn members(&self, ticket: &str) -> Result<i32, ()> {
            let ticket = string(ticket)?;
            let n = unsafe { FariActorMembers(self.0, ticket.as_ptr()) };
            if n < 0 { Err(()) } else { Ok(n) }
        }
    }

    // SAFETY: the bridge issues a live, callback-scoped startup handle.
    unsafe extern "C" fn start(handle: usize) -> c_int {
        let lim = Limits::for_version(ACTIVE_VERSION.load(Ordering::SeqCst) as c_int);
        match std::panic::catch_unwind(|| super::program(&Script(handle, lim, PhantomData))) {
            Ok(Ok(())) => 0,
            _ => 1,
        }
    }

    // SAFETY: every call owns a distinct initialized output and borrows an
    // immutable aligned input, both valid only for this synchronous callback.
    #[allow(dead_code)]
    unsafe extern "C" fn dispatch(input: *const Input, output: *mut Output) -> c_int {
        let result = std::panic::catch_unwind(|| {
            // SAFETY: pointers have the lifetimes and exclusivity above.
            let src = unsafe { input.as_ref() }.ok_or(())?;
            let dst = unsafe { output.as_mut() }.ok_or(())?;
            if src.count <= 0 || !(0.0..=1.0).contains(&src.confidence) {
                return Err(());
            }
            let reply = super::receive(Incoming {
                role: text(&src.role)?,
                kind: text(&src.kind)?,
                from: text(&src.from)?,
                to: text(&src.to)?,
                tokens: words(&src.tokens, src.count, 15)?,
                observation: words(&src.observation, src.observations, 15)?,
                decision: words(&src.decision, src.decisions, 15)?,
                previous: words(&src.previous, src.previous_count, 15)?,
                confidence: src.confidence,
                index: 0,
            })?;
            if !matches!(reply.kind.as_str(), "echo" | "refer" | "which")
                || reply.tokens.len() > V0_FRAME
                || reply.tokens.iter().any(|&v| v > 15)
            {
                return Err(());
            }
            dst.line = reply.line;
            dst.count = reply.tokens.len() as c_int;
            dst.tokens[..reply.tokens.len()].copy_from_slice(&reply.tokens);
            dst.kind.fill(0);
            dst.kind[..reply.kind.len()].copy_from_slice(reply.kind.as_bytes());
            Ok(())
        });
        match result {
            Ok(Ok(())) => 0,
            _ => 1,
        }
    }

    // SAFETY: every call borrows valid C-heap input slices and writes into the
    // caller's distinct C-heap output buffer up to dst.cap elements.
    #[allow(dead_code)]
    unsafe extern "C" fn dispatch_v2(input: *const InputV2, output: *mut OutputV2) -> c_int {
        let lim = Limits::for_version(ACTIVE_VERSION.load(Ordering::SeqCst) as c_int);
        let result = std::panic::catch_unwind(|| {
            // SAFETY: pointers are valid for the duration of this synchronous callback.
            let src = unsafe { input.as_ref() }.ok_or(())?;
            let dst = unsafe { output.as_mut() }.ok_or(())?;
            if src.count <= 0 || src.index < 0 || !(0.0..=1.0).contains(&src.confidence) {
                return Err(());
            }
            let reply = super::receive(Incoming {
                role: text(&src.role)?,
                kind: text(&src.kind)?,
                from: text(&src.from)?,
                to: text(&src.to)?,
                tokens: unsafe { raw_words(src.tokens, src.count, lim.frame, lim.max_symbol) }?,
                observation: words(&src.observation, src.observations, lim.max_symbol)?,
                decision: words(&src.decision, src.decisions, lim.max_symbol)?,
                previous: unsafe { raw_words(src.previous, src.previous_count, lim.frame, lim.max_symbol) }?,
                confidence: src.confidence,
                index: src.index,
            })?;
            let cap = usize::try_from(dst.cap).map_err(|_| ())?;
            if !matches!(reply.kind.as_str(), "echo" | "refer" | "which")
                || reply.tokens.len() > lim.frame
                || reply.tokens.len() > cap
                || reply.tokens.iter().any(|&v| v > lim.max_symbol)
            {
                return Err(());
            }
            dst.line = reply.line;
            dst.count = reply.tokens.len() as c_int;
            if !reply.tokens.is_empty() {
                if dst.tokens.is_null() {
                    return Err(());
                }
                // SAFETY: bridge allocated dst.tokens with capacity `cap` >= reply.tokens.len().
                let out_slice = unsafe { std::slice::from_raw_parts_mut(dst.tokens, reply.tokens.len()) };
                out_slice.copy_from_slice(&reply.tokens);
            }
            dst.kind.fill(0);
            dst.kind[..reply.kind.len()].copy_from_slice(reply.kind.as_bytes());
            Ok(())
        });
        match result {
            Ok(Ok(())) => 0,
            _ => 1,
        }
    }
}

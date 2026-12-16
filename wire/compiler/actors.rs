// Safe surface for the generated program. Only startup receives a Script.
// Every event handler gets owned data and may run on a separate worker.
use actor_runtime::{run, Script};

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

    const FRAME: usize = 256;

    // Mirror the pointer-free records in cmd/farirt/actors.go. The bridge
    // checks both sizes before allowing callbacks into this program.
    #[repr(C)]
    struct Input {
        confidence: f64,
        count: c_int,
        observations: c_int,
        decisions: c_int,
        previous_count: c_int,
        tokens: [u16; FRAME],
        observation: [u16; 15],
        decision: [u16; 15],
        previous: [u16; FRAME],
        role: [u8; 65],
        kind: [u8; 6],
        from: [u8; 65],
        to: [u8; 65],
    }

    #[repr(C)]
    struct Output {
        line: c_int,
        count: c_int,
        tokens: [u16; FRAME],
        kind: [u8; 6],
    }

    #[cfg_attr(target_os = "macos", link(name = "CoreFoundation", kind = "framework"))]
    #[cfg_attr(target_os = "macos", link(name = "Security", kind = "framework"))]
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
        fn FariActorControl(
            handle: usize,
            op: *const c_char,
            name: *const c_char,
            arg: *const c_char,
            limit: c_int,
        ) -> c_int;
        fn FariActorSpawn(handle: usize, name: *const c_char, role: *const c_char) -> c_int;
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
        fn FariActorWait(handle: usize, ticket: *const c_char, dst: *mut u16) -> c_int;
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

    pub(super) fn run(digest: &str, memory: &str, retain: i32) {
        let args: Vec<_> = std::env::args_os()
            .skip(1)
            .map(|s| CString::new(s.as_encoded_bytes()).expect("NUL in argument"))
            .collect();
        let argv: Vec<_> = args.iter().map(|s| s.as_ptr()).collect();
        let argc = c_int::try_from(argv.len()).expect("too many arguments");
        let digest = CString::new(digest).expect("invalid source digest");
        let memory = CString::new(memory).expect("invalid memory name");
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

    fn string(s: &str) -> Result<CString, ()> {
        CString::new(s).map_err(|_| ())
    }

    fn words(src: &[u16], count: c_int) -> Result<Vec<u16>, ()> {
        let n = usize::try_from(count).map_err(|_| ())?;
        let values = src.get(..n).ok_or(())?;
        if values.iter().any(|&v| v > 15) {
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
    pub(super) struct Script(usize, PhantomData<*mut ()>);

    #[allow(dead_code)]
    impl Script {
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

        pub(super) fn send(
            &self,
            from: &str,
            to: &str,
            ticket: &str,
            kind: &str,
            source: &str,
            tokens: &[u16],
        ) -> Result<(), ()> {
            if tokens.len() > FRAME || tokens.iter().any(|&v| v > 15) {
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

        pub(super) fn wait(&self, ticket: &str) -> Result<Vec<u16>, ()> {
            let ticket = string(ticket)?;
            let mut dst = [0u16; FRAME];
            // SAFETY: Go borrows the ticket and writes up to FRAME symbols
            // into this exclusive, initialized output buffer before return.
            let n = unsafe { FariActorWait(self.0, ticket.as_ptr(), dst.as_mut_ptr()) };
            words(&dst, n)
        }
    }

    // SAFETY: the bridge issues a live, callback-scoped startup handle.
    unsafe extern "C" fn start(handle: usize) -> c_int {
        match std::panic::catch_unwind(|| super::program(&Script(handle, PhantomData))) {
            Ok(Ok(())) => 0,
            _ => 1,
        }
    }

    // SAFETY: every call owns a distinct initialized output and borrows an
    // immutable aligned input, both valid only for this synchronous callback.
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
                tokens: words(&src.tokens, src.count)?,
                observation: words(&src.observation, src.observations)?,
                decision: words(&src.decision, src.decisions)?,
                previous: words(&src.previous, src.previous_count)?,
                confidence: src.confidence,
            })?;
            if !matches!(reply.kind.as_str(), "echo" | "refer" | "which")
                || reply.tokens.len() > FRAME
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
}

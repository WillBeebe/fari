// A single serialized dispatch would stall at the barrier. Go owns the
// timeout for the whole test process, including this native callback.
use std::sync::{Barrier, OnceLock};
static RENDEZVOUS: OnceLock<Barrier> = OnceLock::new();

fn main() {
    run(&"8".repeat(64), "lab", 1)
}

fn program(s: &Script) -> Result<(), ()> {
    s.spawn("sender", "sender")?;
    for n in 0..4 {
        s.spawn(&format!("box{n}"), &"x".repeat(64))?;
    }
    for n in 0..4 {
        let to = format!("box{n}");
        s.send("sender", &to, &format!("first{n}"), "teach", "", &[n; 256])?;
        s.send("sender", &to, &format!("next{n}"), "say", "decision", &[])?;
    }
    for n in (0..4).rev() {
        assert!(s.wait(&format!("next{n}"))?.is_empty());
        assert_eq!(s.wait(&format!("first{n}"))?, [n; 256]);
    }
    Ok(())
}

fn receive(m: Incoming) -> Result<Reply, ()> {
    assert_eq!(m.from, "sender");
    assert_eq!(m.role, "x".repeat(64));
    assert_eq!(m.observation, [15; 15]);
    assert_eq!(m.confidence, 0.75);
    let n = m.decision[0];
    assert_eq!(m.to, format!("box{n}"));
    if m.kind == "teach" {
        assert!(m.previous.is_empty());
        assert_eq!(m.tokens, [n; 256]);
        RENDEZVOUS.get_or_init(|| Barrier::new(4)).wait();
        Ok(Reply {
            kind: "echo".into(),
            tokens: m.tokens,
            line: 23,
        })
    } else {
        assert_eq!(m.kind, "say");
        assert_eq!(m.tokens, [4, 5]);
        assert_eq!(m.previous, [n; 256]);
        Ok(Reply {
            kind: "which".into(),
            tokens: Vec::new(),
            line: 26,
        })
    }
}

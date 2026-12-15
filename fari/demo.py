"""A generated misreading over real local Comlink sockets. No models required."""

from hashlib import sha256

from .transport import circuit


def demonstrate():
    bundle = sha256(b"fari/demo/1").hexdigest()
    with circuit(bundle, "origin", "reviewer") as ch:

        def send(who, kind, values, prior=None):
            key = ch.send(who, kind, values, reply_to=prior)
            frame = ch.read(key)
            print(f"{frame.seq}  {who}  {kind:8s}  {list(frame.tokens)}")
            return key

        # Fictional example, with a previously negotiated explicit reply dictionary.
        dispute, confirm, topic = 6, 2, 1
        intent = (dispute, topic)
        start = send("a", "part", [5])
        last = send("a", "end", [15, 8], start)
        guess = send("b", "echo", [confirm, topic], last)
        if ch.read(guess).tokens != intent:
            mismatch = send("a", "refer", [], guess)
            question = send("b", "which", [], mismatch)
            corrected = send("a", "clarify", list(intent), question)
            if ch.read(corrected).tokens != intent:
                raise RuntimeError("failed to repair reading")
        print("Received an explicit dispute. No real decision or obligation created.")
        return ch.root


if __name__ == "__main__":
    print("Replica root", demonstrate())

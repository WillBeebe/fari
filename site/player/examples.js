'use strict';

// The compiler pane and the editor run the same text, including blank lines.
const FariExamples = {
  'echo_loop.fari': `fari 3
input <01><03><05><08>

# Play the phrase three times
repeat 3
    call   = a <say> $input
    answer = b <echo> $call @call
    if answer != call
        break
    end
    coda = a <say><08><05><03><01> @answer
    heard = b <echo> $coda @coda
    expect heard == coda
end`,
  'call_and_response.fari': `fari 3
# A phrase in D Dorian
input <01><03><05><08><10><08><05><03>

# Send the melody and listen for an echo
call   = a <say> $input
answer = b <echo> $call @call

if answer == call
    coda  = a <say><08><10><12><10><08><05><01> @answer
    heard = b <echo> $coda @coda
    expect heard == coda
end`,
  'snapshot.fari': `fari 1
# Three notes: selective writer, opted in, replace all.
# Each "yes" raises the note by one octave.
input <08><10><05>

request  = a <say> $input
eligible = b <echo><08><10><05> @request

if request == eligible
    choice = a <refer> "rows" @eligible
    serve /snapshot $choice
else
    choice = a <refer> "full" @eligible
    serve /snapshot $choice
end`,
  'harmony.fari': `fari 2

decision harmony
    input voices 2
    if voices == 1
        grant "solo" because "One voice sings."
    else
        if voices == 2
            grant "duet" because "Two voices sing together."
        else
            grant "choir" because "Many voices sing."
        end
    end
end`,
  'quarter_tones.fari': `fari 3
# Climb from D5 in quarter tones
low  = a <say><15><16><17><18><19><20>
mid  = b <say><21><22><23><24><25><26> @low
high = a <say><27><28><29><30><31><32> @mid

# Resolve an octave above the opening note
final = b <say><33><35><37><39> @high`,
  'repair.fari': `fari 1
# The listener comes in with a reading of her own.
input <01><05><08><00><10><09><08><05>
opening = a <part><01><03><05>
song = a <end><00><10><09><08><05> @opening
reading = b <echo> $input @song

if reading != song
    dissent = a <refer> @reading
    question = b <which> @dissent
    answer = a <clarify> $song @question
    heard = b <echo> $answer @answer
    expect heard == song
else
    coda = a <say><03><02><01> @reading
    close = b <echo> $coda @coda
end`,
  'vote.fari': `fari 2
# Five panel reviewers vote on a proposal: panel[0] abstains, panel[1..3] vote
# "yes", and panel[4] votes "no". Abstentions count toward replied (5/5) but
# are excluded from votes cast (4), so 3 "yes" wins a majority (3 > 4/2).
spawn conductor
spawn panel[5] as reviewer

when reviewer receives <say> as prompt
    if prompt != "ship"
        reply <echo> $prompt
    else
        if index == 0
            abstain
        else
            if index < 4
                reply <echo> "yes"
            else
                reply <refer> "no"
            end
        end
    end
end

round = send conductor to panel <say> "ship"
votes = tally round within 10s
yes   = count of votes "yes"
cast  = count of votes
expect replied round == 5 and members round == 5
expect cast == 4 and yes == 3
expect quorum votes 3
expect quorum votes "yes" 3
expect majority votes "yes" quorum 3
expect not unanimous votes "yes" quorum 3
expect not veto votes "block"

done  = send conductor to panel[1] <say> "passed"
heard = await done
expect heard == "passed"`,
  'answer.fari': `fari 3
# Five symbols, 64 choices each. Override with -input to try a different phrase.
input <00><16><31><47><63>
call = a <say> $input
answer = b <echo> $call @call
expect answer == call`,
  'server.fari': `fari 1
hello = a <say> "Hello, world!"
heard = b <echo> $hello @hello
expect heard == hello
serve / $heard`,
  'task_tier.fari': `fari 2
input name      "task"
input purpose   ""
input paths     0
input read_only <00>

set critical_words "auth crypto security billing"
set lite_words     "scout explore summarize lint"
phrases risky      "race condition, breaking change"

chosen = match name | purpose | paths | read_only
    in critical_words | _              | _    | _    -> "critical"
    _                 | contains risky | _    | _    -> "critical"
    _                 | _              | >= 10| _    -> "complex"
    in lite_words     | _              | <= 3 | <01> -> "trivial"
    _                 | _              | _    | _    -> "standard"
end

answer = a <say> $chosen
serve /tier $answer`,
  'ladder.fari': `fari 2
input ladder "broken-a degraded-b tier-b tier-c"
input mode   "auto"

set unavailable "broken-a degraded-b"
set allowed     "tier-a tier-b tier-c"

refrain pick_first(candidates) depth 16
    head = first of candidates
    if empty head
        return ""
    end
    if head in allowed and not head in unavailable
        return head
    end
    return pick_first(after candidates)
end

chosen = pick_first(ladder)
recourse chosen, "human-review"
grant chosen because "first eligible candidate"`,
  'migrate.fari': `fari 1
supervisor root restarts 1
supervisor workers under root restarts 2
spawn caller_a under root
spawn caller_b under root
spawn relay as listener under workers

when listener receives <say> as cue
    reply <echo> $cue
end
when caller_b receives <say> as note
    reply <echo> $note
end

pause relay
east  = send caller_a to relay <say> "dawn"
west  = send caller_b to relay <say> "dusk"
aside = send caller_a to caller_b <say> "still here"
await aside
migrate relay to node_b
await west
await east`,
  'orbital_rescue.fari': `fari 5
export application orbital_rescue

profile name "rescue" max_loop_steps 1024 max_alloc_bytes 65536

export choice Verdict
  Dock
  Hold
  Abort
end

pure fn assess(fuel: UInt32, distance: UInt32, aligned: Bool) -> Verdict
  if fuel < 15u32 then
    Abort
  else
    if distance <= 4u32 && aligned then Dock else Hold end
  end
end

export pure fn rescue() -> Verdict
  assess(82u32, 3u32, true)
end`,
  'consensus_signal.fari': `fari 5
export application consensus_signal

profile name "quorum" max_loop_steps 1024 max_alloc_bytes 65536

export record CouncilResult
  votes: UInt32
  accepted: Bool
end

pure fn confirm(votes: UInt32, total: UInt32) -> CouncilResult
  CouncilResult { votes: votes, accepted: votes >= 3u32 && total >= 5u32 }
end

export pure fn council() -> CouncilResult
  confirm(4u32, 5u32)
end`,
  'signal_remix.fari': `fari 5
export application signal_remix

profile name "signal" max_loop_steps 1024 max_alloc_bytes 65536

export pure fn transmission() -> Utf8<0, 80>
  let signal: UInt32 = 88u32
  if signal >= 80u32 then
    "Signal acquired. Welcome home."
  else
    "Listening in the dark."
  end
end`,
  'million8_capsule.fari': `fari 5
export application million8_capsule

# Eight million-symbol identifiers, packed into twenty bytes.
profile name "capsule" max_loop_steps 256 max_alloc_bytes 4096 max_call_depth 8

pure fn beacon() -> Million8<Raw>
  million8("<000001><000042><065536><999999><000017><001234><000003><000008>")
end

export pure fn transmit() -> Utf8<64, 64>
  spell8(beacon())
end

export pure fn pack_capsule() -> Bytes<20, 20>
  pack8(beacon())
end

export pure fn verify_capsule() -> Result<Million8<Raw>, Unit>
  match unpack8(pack8(beacon()))
    Ok(word) -> parse8(spell8(word))
    Err(_) -> Err(())
  end
end`,
};

generator sym_gen
    kind int_range
    output Int64
    min_int 0
    max_int 63
end

property sound_midi_monotonic_range
    forall s: Int64 from sym_gen
    invariant valid_midi_range(s)
    max_cases 32
    shrink_max_steps 4
end

scenario sound_boundaries
    entry valid_midi_range
    seed 42
    event at 0ms call 12
    assert ok sound_boundaries_ok() == true "D Dorian scale, quarter tones, durations, and pulse accents match"
end

package spec

import (
	"strings"
	"testing"
)

// Pin the full pre-self-hosting tables independently of both the generated
// schedule and the issuer descriptors. Presence matters even for zero-cost move.
func TestPrimitiveWorkTables(t *testing.T) {
	reference := map[PrimitiveCost]string{
		{}: "move",
		{Steps: 1}: `alloc at checked_add checked_div checked_mul checked_percent checked_sub
			compose_patch copy drop eq fields first_of free freeze get head inspect is_ready len
			majority mount narrow preview quorum same_receipt unanimity veto`,
		{Steps: 1, PerElement: 1}: `append contains contains_question count filter line map
			parse_line partition reemit same_source same_tokens zip zip_checked zip_shortest`,
		{Steps: 1, PerElement: 2}: "decode decode_preserved encode",
		{Steps: 2}: `append_writer await cancel clarify echo end finish_writer part
			play_cue publish recalled refer release remember say teach which`,
		{Steps: 2, PerElement: 1}: "all any checksum parse tally",
		{Steps: 3}:                "open_writer propose submit",
		{Steps: 4}:                "commit plan_hedge",
	}
	custody := map[PrimitiveCost]string{
		{}: "move",
		{Steps: 1}: `at checkStaticModulus checkStaticParams checked_add checked_div checked_mul
			checked_percent checked_sub copy drop eq fields first_of freeze get head len narrow refineModulus`,
		{Steps: 1, PerElement: 1}: "append filter map partition zip zip_checked zip_shortest",
		{Steps: 2}: `abortSetup abortTallyKey closeLease closeNextLease refineParams releaseTally
			verifyCiphertext verifyShareProof verifyTally`,
		{Steps: 4}: "beginSetup beginTallyKey combineTally contribute decryptTally finishSetup",
	}
	for _, tc := range []struct {
		profile func() Profile
		want    map[PrimitiveCost]string
	}{
		{DefaultProfile, reference},
		{CompactProfile, reference},
		{V0Profile, reference},
		{GoCustodyProfile, custody},
	} {
		t.Run(tc.profile().Name, func(t *testing.T) {
			// Destructively consume a caller's copy, then check a fresh profile.
			for range 2 {
				table := tc.profile().Primitives
				for want, names := range tc.want {
					for _, name := range strings.Fields(names) {
						if got, ok := table[name]; !ok || got != want {
							t.Errorf("%s: got %+v (present=%v), want %+v", name, got, ok, want)
						}
						delete(table, name)
					}
				}
				if len(table) != 0 {
					t.Errorf("unexpected primitive costs: %v", table)
				}
			}
		})
	}
}

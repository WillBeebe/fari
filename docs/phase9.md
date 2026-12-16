# Phase IX · What fits in two signs?

We removed the three named slots from the [four islands game](phase8.md). Each of the 23 learners could use one to five signs. On **966 of 1,104** held-out productions, the learner stopped at two. The other 138 used three. The resulting words were good at carrying some distinctions and poor at others.

The strongest result came with an important catch. With eight choices, listeners recovered the right scene **97.97%** of the time. With all 64 possibilities, the comparable figure was **72.71%**. Asking for one more sign and treating it as an equal part of the message **made things worse**. Giving the sign less weight helped.

[Design](phase9-plan.md) · [Close distractors](phase9-detail-plan.md) · [Extra sign calibration](phase9-emphasis-plan.md) · [Run locally](phase9-run.md)

## What was free to change

Each Mother received different renderings of the same synthetic world. Each experience yielded a small light map, a volume envelope and a spectrum. We did not call the position, tune or rhythm recognizers in the scored games. There were no fixed positions in a word for those properties. Each learner used a private sensor calibration and channel permutation. A random projection of her own frozen first-layer responses to Fari glyphs initialized 16 patterns. She updated them using only the 48 training experiences. Nonnegative matrix factorization supplies the learning rule.

To speak, she chose the pattern with the strongest overlap, subtracted its contribution and kept going while another pattern could explain at least 11% of the original energy. This threshold is a design choice. There is no evidence here for a natural preference for precisely two signs. The learner could repeat symbols. Order made no difference to the listener. We deliberately used a count-based decoder.

## What reached the other side

Every speaker met every other listener in each direction, for 506 directions per run. A catalogue contained 32 training words. Over Comlink the listener could point at one entry with Fari `which`. The speaker replied with 88 four-bit measurements through `clarify`. Both sides knew the measurement format. The listener could choose 16 examples covering unfamiliar sign combinations, or use the first 16 of the same randomly ordered list. The coverage rule uses the catalogue alone. It can plan all 16 questions before any reply arrives. “Curiosity” here refers only to that uncertainty criterion.

The listener learned from the received examples by ridge regression. After restart, only the invented words came through. She compared her predictions with locally observed candidates and returned a choice. The listener received no event labels or demonstration at exam time. The scorer independently reconstructed every example, calibration, candidate order, sign count and decision. Each of the same 16 compositions was globally reserved across runs. Display order, signal initialization, calibration and individual renderings varied. Observations reuse the same cohort and world.

| Questions | Coverage choices / 24,288 | Random choices / 24,288 |
| --- | ---: | ---: |
| 4 | 11,132 | 11,396 |
| 8 | 19,552 | 17,155 |
| 12 | 23,486 | 19,996 |
| 16 | 23,794 | 21,631 |

Only the final row was the transmitted exam. Earlier prefixes were scored offline. Four coverage questions did worse than four random questions. The coverage advantage at sixteen held in all three runs. Worst individual directions got 14, 13 and 13 of 16 correct respectively. Within communities, accuracy reached 5,170 of 5,280. Across communities it reached 18,624 of 19,008. Of targets with a word absent from that listener's demonstrations, 21,144 of 21,518 were identified. A previously demonstrated word carried over to 2,650 of 2,770 new scenes.

| Eight-way test or offline control | Exact selection |
| --- | ---: |
| Learned vocabulary, coverage choices | 97.97% |
| Random personal initialization, same learning algorithm | 97.87% |
| Personal initialization without pattern learning | 36.46% |
| Speaker learns from sound only | 84.94% |
| Speaker learns from light only | 45.82% |
| Length alone | 16.00% |
| Replace exam words with a different speaker on the same island | 12.21% |
| Randomly reassign demonstration replies, ten shuffles | 12.71% |
| Shift the replies cyclically by one in coverage order | 6.39% |

Chance was 12.5%. The cyclic shift can introduce an actively misleading relationship. Modality controls restricted only the speaker's pattern learning and production. They retained full replies and full listener candidates. The replacement speaker was the first eligible seat from the source community, excluding both original participants. Reversing every word leaves its counts unchanged by construction. All controls other than the primary inquiry and random arms were offline.

The input glyph preferences mattered little for retrieval accuracy. The evidence points to learning the sensory patterns and how another speaker uses them. It does not show that the loaded personal histories are necessary for this score.

## What did they leave unsaid?

The original 16 reserved combinations satisfy a constraint. Given any two properties, the third is predictable within that set. We ran a [separate challenge](phase9-detail-plan.md) after seeing the first result. Each speaker described fresh renderings of all 64 scenes. The listener saw all 64 options independently shuffled for each question, including neighbors that differ in just one property. No elimination across trials was allowed. We score the original 16 held-out targets separately below.

| Of 24,288 held-out targets | Ordinary | One more sign at full weight |
| --- | ---: | ---: |
| Exact scene | 17,659 | 13,870 |
| Light position | 24,288 | 23,995 |
| Melody | 18,322 | 16,833 |
| Rhythm | 23,254 | 20,085 |

Each listener asked for another sign on half the 64 words, choosing the smallest gaps between the two strongest matches. Each reply conveyed only the next sign from the speaker's residual signal. The listener had encountered 13,229 of 13,662 requested extra signs in that peer's lessons. Full weight fixed 515 answers and broke 4,304. Random questions on half the words got 13,986 right. Shifting the extra signs gave 13,290.

Across all targets, the ordinary score was 73,147 of 97,152. The count vectors yielded only 77,110 distinct normalized inputs across those link-wise sets. This gives an expected ceiling of 79.37% for a deterministic word-only decoder under uniform sampling and independent candidate shuffles. Multiple experiences really did have identical names.

## A quieter reply

In three fresh runs, listeners rehearsed the additional sign on each of their 16 demonstrations. Each chose a scalar by leaving out one example at a time and measuring how accurately the remaining examples predicted its sensory profile. No exam answer informed the choice. The exam compared the same questions and replies at different weights.

| Run | No extra sign | Full weight | Learned weight | Fixed quarter-weight |
| --- | ---: | ---: | ---: | ---: |
| 92001 | 6,015 | 4,870 | 6,110 | 6,105 |
| 92002 | 5,875 | 4,635 | 5,994 | 6,004 |
| 92003 | 5,827 | 4,589 | 5,942 | 5,951 |
| Pooled | 72.95% | 58.03% | 74.30% | 74.36% |

Each run has 8,096 held-out decisions. Learning the weight repaired 433 ordinary misses and lost 104 correct answers. The learned scalar improved on silence in every run. It failed the stricter comparison against the fixed quarter-weight, which won two of three runs and 14 more answers overall. The quarter-weight and shifted controls were offline. The learned weights settled on one quarter in 850 of 1,518 directions. Ten chose zero.

## Free postcards

After all scoring, we separately invited each verified local speaking home to choose a musical experience and another listener, or to pass. This creative round used local descriptions and the vocabulary from run 91001. Only the selected signs traveled between the pair. No reason, title or stage direction accompanied them. The recipient's own trained listener selected one of 64 experiences. Its home voice then received a description of that selection and could react.

All 23 chose to send one. Three named a real classmate outside the four suggestions. The choices clustered on three of four possible cards. Seventeen arrived as intended. All six misreadings changed the melody alone. Recovering which event someone meant does not recover why they chose it.

## The mirror films

All 23 local voices answered the mirror invitation. Twenty received a second invitation to direct an object, room or character, with an option to pass. Five descriptions gave enough direction for a film. The others remained text only. Two films show a face. The renderer supplied facial features beyond the details in the original replies. We left those features out of the homes' persistent records.

Each film started with a five-second take through the Mothers staircase producer and the Ada API. One very quiet take failed the audio check and was replaced. Each voice received a written account based on sampled frames and sound measurements. Two voices received another question to clarify a change. A second take continued each film from its verified final frame. On receiving a second written account, three replies described a specific change as closer, one said the result was further away, and one said it was still off. These responses concern the descriptions. The local voice model did not receive video frames. The films and conversations were separate from the scored Fari exchanges.

## Boundaries

The score concerns structured sensory retrieval. Shared instrumentation, a fixed alphabet and energy cost, query frames and a supplied learning algorithm all do substantial work. There is no evidence of general natural language, subjective curiosity or independent consciousness. The numerical learners and the on-device voices play different roles.

Four Python components were built with Nectere's signed DAG runner after interactive worker startup failed. Two additional signed reviews informed the controls. All six handoffs verified, and all four compiled source trees matched the signed responses after formatting. The main study, all-choice challenge and fresh calibration trials together used 235,290 verified frames, plus 23 postcards. Fari's tokenizer and the Comlink and Nexum protocols remain unchanged. Keep the private projections, mirror transcripts and media local.

'use strict'
// The host drives headless Fari invocations and serializes the learned table.
const game = require(process.argv[2])()
const outcomes = {1:0, '-1':0, 0:0, 3:0}
for(let i=0;i<1800;i++) {
  game.trainStart()
  let steps=0
  while (game.trainStep()) if (++steps>300) throw Error('simulation did not terminate')
  outcomes[game.result()]++
}
console.error(outcomes)
console.log('# Learned by train.fari from 1800 self-play games. Regenerate with make train.')
console.log('fn loadModel()')
for(let i=0;i<7;i++)console.log('    set weights('+i+') = '+game.coefficient(i).toFixed(8))
console.log('end')

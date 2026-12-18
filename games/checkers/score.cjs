// Offline replay. Alpha-beta searches five complete turns, including every
// jump in a chain, with independent material scoring from the Fari fixture.
'use strict'
const fs = require('node:fs')
const assert = require('node:assert/strict')
const create = require('./build/test.cjs')
const rows = fs.readFileSync(process.argv[2],'utf8').trim().split('\n').map(line=>JSON.parse(line))
const run = rows.shift()
const advance = (g,m) => assert.equal(g.advance(Math.floor(m/64),m%64),1)
function search(g, depth, slot, alpha, beta) {
  if (!depth || g.result()) return g.balance()
  const side = g.toMove()
  g.remember(slot)
  let best = -Infinity*side
  for (let i=0; i<g.options(); i++) {
    advance(g,g.moveAt(i))
    const score = search(g, depth - Number(g.toMove() !== side), slot+1, alpha, beta)
    g.recall(slot)
    if (side===1) {
      best = Math.max(best,score)
      alpha = Math.max(alpha,best)
    } else {
      best = Math.min(best,score)
      beta = Math.min(beta,best)
    }
    if (alpha >= beta) break
  }
  return best
}
const wins = {ember:0, opponent:0, draw:0}
const latency = {ember:[], opponent:[]}
const agreement = {ember:0, greedy:0, opponent:0}
let g,remote,positions=0,tied=0,cost=0,gameNumber=0,retries=0
for (const row of rows) {
  if ('game' in row) {
    assert.ok(!g)
    assert.equal(row.game,gameNumber++)
    assert.equal(row.remote,row.game%2 ? -1 : 1)
    g=create()
    remote=row.remote
    if (row.opening!==null) advance(g,row.opening)
    continue
  }
  if ('result' in row) {
    assert.ok([1,-1,3].includes(row.result))
    assert.equal(g.result(),row.result)
    wins[row.result===3?'draw':row.result===remote?'opponent':'ember']++
    g=null
    continue
  }
  assert.equal(row.side,g.toMove())
  assert.equal(row.forced,g.options()===1)
  if (!row.forced) {
    if (run.route!=='local' || row.side!==remote) assert.ok(Number.isFinite(row.ms) && row.ms>=0)
    retries += (row.attempt || 1) - 1
    if (row.ms != null) latency[row.side===remote?'opponent':'ember'].push(row.ms)
    cost+=row.billed||0
    if (row.side === remote) {
      const options = Array.from({length:g.options()},(_,i)=>g.moveAt(i))
      if (run.route!=='local') {
        assert.equal(row.served,run.model)
        assert.deepEqual([...row.order].sort(),[...options].sort())
      }
      const greedy = g.greedy()
      g.remember(0)
      assert.equal(g.playBoth(),1)
      const local=g.previous()
      g.recall(0)
      const values=options.map(m=>{
        advance(g,m)
        const value = remote*search(g,5-Number(g.toMove()!==remote),1,-Infinity,Infinity)
        g.recall(0)
        return value
      })
      const best=Math.max(...values)
      if (best===Math.min(...values)) tied++
      else {
        positions++
        if (values[options.indexOf(row.move)]===best) agreement.opponent++
        if (values[options.indexOf(local)]===best) agreement.ember++
        if (values[options.indexOf(greedy)]===best) agreement.greedy++
      }
    }
  }
  if (row.side!==remote && !row.forced) {
    // Replay the original PRNG sequence, including the choices just before
    // a shadow decision. Forced moves never ran the policy.
    assert.equal(g.playBoth(),1)
    assert.equal(g.previous(),row.move)
  } else advance(g,row.move)
}
assert.ok(!g)
assert.equal(Object.values(wins).reduce((a,b)=>a+b,0),run.games)
const timing={}
for (const [name,samples] of Object.entries(latency)) {
  if (!samples.length) continue
  samples.sort((a,b)=>a-b)
  const percentile = p => Number(samples[Math.ceil(p*samples.length)-1].toFixed(4))
  timing[name]={count:samples.length,median_ms:percentile(0.5),p95_ms:percentile(0.95)}
}
console.log(JSON.stringify({...run,wins,timing,positions,tied,agreement,retries,cost},null,2))

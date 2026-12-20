// Offline replay. Alpha-beta searches five complete turns, including every
// jump in a chain, with independent material scoring from the Fari fixture
// and pure scoring/classification decisions compiled from score_policy.fari.
'use strict'
const fs = require('node:fs')
const assert = require('node:assert/strict')
const create = require('./build/test.cjs')
const policy = require('./score_policy.cjs')

const OFFSET = 100000
const NEG_INF = 0
const POS_INF = 200000

const toSide = s => {
  if (s === 1) return policy.Red
  if (s === -1) return policy.Ivory
  throw new assert.AssertionError({ message: `unexpected side: ${s}` })
}
const fromSide = side => (side === policy.Red ? 1 : -1)
const toResultCode = r => {
  if (r === 1) return policy.RedWin
  if (r === -1) return policy.IvoryWin
  if (r === 3) return policy.Draw
  return policy.Ongoing
}
const toQuarterScore = balance => Math.round(balance * 4) + OFFSET
const bucketKey = bucket => {
  if (bucket === policy.BucketDraw) return 'draw'
  if (bucket === policy.BucketOpponent) return 'opponent'
  if (bucket === policy.BucketEmber) return 'ember'
  throw new assert.AssertionError({ message: `invalid outcome bucket: ${bucket?.tag}` })
}

const rows = fs.readFileSync(process.argv[2],'utf8').trim().split('\n').map(line=>JSON.parse(line))
const run = rows.shift()
const isLocalRoute = run.route === 'local'
const advance = (g,m) => assert.equal(g.advance(Math.floor(m/64),m%64),1)
function search(g, depth, slot, alpha, beta) {
  if (policy.searchAction(depth, g.result() !== 0) === policy.EvalLeaf) {
    return toQuarterScore(g.balance())
  }
  const rawSide = g.toMove()
  const side = toSide(rawSide)
  g.remember(slot)
  let best = policy.initialBest(side)
  for (let i=0; i<g.options(); i++) {
    advance(g,g.moveAt(i))
    const nextDepth = policy.nextSearchDepth(depth, g.toMove() !== rawSide)
    const score = search(g, nextDepth, slot+1, alpha, beta)
    g.recall(slot)
    const step = policy.alphaBetaUpdate(side, score, best, alpha, beta)
    best = step.best
    alpha = step.alpha
    beta = step.beta
    if (step.prune) break
  }
  return best
}
const wins = {ember:0, opponent:0, draw:0}
const latency = {ember:[], opponent:[]}
const agreement = {ember:0, greedy:0, opponent:0}
let g,remote,remoteSide,positions=0,tied=0,cost=0,gameNumber=0,retries=0
for (const row of rows) {
  if ('game' in row) {
    assert.ok(!g)
    assert.equal(row.game,gameNumber++)
    assert.equal(row.remote,fromSide(policy.expectedRemoteSide(Boolean(row.game%2))))
    g=create()
    remote=row.remote
    remoteSide=toSide(remote)
    if (row.opening!==null) advance(g,row.opening)
    continue
  }
  if ('result' in row) {
    const bucket = policy.classifyResult(toResultCode(row.result), remoteSide)
    assert.notEqual(bucket, policy.BucketInvalid)
    assert.equal(g.result(),row.result)
    wins[bucketKey(bucket)]++
    g=null
    continue
  }
  assert.equal(row.side,g.toMove())
  assert.equal(row.forced,g.options()===1)
  const isRemote = row.side === remote
  if (!row.forced) {
    if (policy.requireTimingCheck(isLocalRoute, isRemote)) {
      assert.ok(Number.isFinite(row.ms) && row.ms>=0)
    }
    retries += (row.attempt || 1) - 1
    const latBucket = policy.latencyBucket(row.forced, isRemote, row.ms != null)
    if (latBucket === policy.LatencyOpponent) latency.opponent.push(row.ms)
    else if (latBucket === policy.LatencyEmber) latency.ember.push(row.ms)
    cost+=row.billed||0
    if (isRemote) {
      const options = Array.from({length:g.options()},(_,i)=>g.moveAt(i))
      if (policy.requireRemoteOrderCheck(isLocalRoute)) {
        assert.equal(row.served,run.model)
        assert.deepEqual([...row.order].sort(),[...options].sort())
      }
      const greedy = g.greedy()
      g.remember(0)
      assert.equal(g.playBoth(),1)
      const local=g.previous()
      g.recall(0)
      const sign = policy.perspectiveSign(remoteSide)
      const values=options.map(m=>{
        advance(g,m)
        const nextDepth = policy.nextSearchDepth(5, g.toMove()!==remote)
        const rawQ = search(g, nextDepth, 1, NEG_INF, POS_INF)
        g.recall(0)
        return sign === policy.KeepSign ? (rawQ - OFFSET) : (OFFSET - rawQ)
      })
      const best=Math.max(...values)
      const tally = policy.evaluatePositionAgreement(
        best===Math.min(...values),
        values[options.indexOf(row.move)]===best,
        values[options.indexOf(local)]===best,
        values[options.indexOf(greedy)]===best
      )
      if (tally.is_tied) tied++
      if (tally.count_position) positions++
      if (tally.opp_agrees) agreement.opponent++
      if (tally.ember_agrees) agreement.ember++
      if (tally.greedy_agrees) agreement.greedy++
    }
  }
  if (policy.replayAction(row.forced, isRemote) === policy.ReplayLocalPolicy) {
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

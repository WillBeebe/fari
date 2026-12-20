'use strict'
const { test } = require('node:test')
const assert = require('node:assert/strict')
const { execFileSync } = require('node:child_process')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const policy = require('./score_policy.cjs')

test('score_policy exports Fari contract metadata and side/result classification', () => {
  assert.equal(policy.FARI_TARGET, 'js')
  assert.match(policy.FARI_CONTRACT_SHA256, /^[0-9a-f]{64}$/)
  assert.equal(policy.expectedRemoteSide(false), policy.Red)
  assert.equal(policy.expectedRemoteSide(true), policy.Ivory)

  assert.equal(policy.classifyResult(policy.Draw, policy.Red), policy.BucketDraw)
  assert.equal(policy.classifyResult(policy.Draw, policy.Ivory), policy.BucketDraw)
  assert.equal(policy.classifyResult(policy.RedWin, policy.Red), policy.BucketOpponent)
  assert.equal(policy.classifyResult(policy.RedWin, policy.Ivory), policy.BucketEmber)
  assert.equal(policy.classifyResult(policy.IvoryWin, policy.Ivory), policy.BucketOpponent)
  assert.equal(policy.classifyResult(policy.IvoryWin, policy.Red), policy.BucketEmber)
  assert.equal(policy.classifyResult(policy.Ongoing, policy.Red), policy.BucketInvalid)
})

test('score_policy alpha-beta bounds, depth stepping, and boundary enforcement', () => {
  assert.equal(policy.initialBest(policy.Red), 0)
  assert.equal(policy.initialBest(policy.Ivory), 200000)
  assert.equal(policy.perspectiveSign(policy.Red), policy.KeepSign)
  assert.equal(policy.perspectiveSign(policy.Ivory), policy.InvertSign)

  assert.equal(policy.searchAction(0, false), policy.EvalLeaf)
  assert.equal(policy.searchAction(3, true), policy.EvalLeaf)
  assert.equal(policy.searchAction(3, false), policy.ExpandNode)

  assert.equal(policy.nextSearchDepth(5, true), 4)
  assert.equal(policy.nextSearchDepth(5, false), 5)
  assert.equal(policy.nextSearchDepth(1, true), 0)

  const redStep = policy.alphaBetaUpdate(policy.Red, 100024, 100000, 100000, 100020)
  assert.deepEqual(redStep, { best: 100024, alpha: 100024, beta: 100020, prune: true })

  const ivoryStep = policy.alphaBetaUpdate(policy.Ivory, 99980, 100010, 99990, 100020)
  assert.deepEqual(ivoryStep, { best: 99980, alpha: 99990, beta: 99980, prune: true })

  const noPrune = policy.alphaBetaUpdate(policy.Red, 100010, 100000, 100000, 100050)
  assert.deepEqual(noPrune, { best: 100010, alpha: 100010, beta: 100050, prune: false })

  assert.throws(() => policy.nextSearchDepth(0, true), policy.FariError)
  assert.throws(() => policy.alphaBetaUpdate(policy.Red, 200001, 0, 0, 200000), policy.FariError)
})

test('score_policy timing, latency, replay, and position agreement rules', () => {
  assert.equal(policy.requireTimingCheck(false, true), true)
  assert.equal(policy.requireTimingCheck(true, false), true)
  assert.equal(policy.requireTimingCheck(true, true), false)
  assert.equal(policy.requireRemoteOrderCheck(false), true)
  assert.equal(policy.requireRemoteOrderCheck(true), false)

  assert.equal(policy.latencyBucket(true, true, true), policy.LatencyIgnore)
  assert.equal(policy.latencyBucket(false, true, false), policy.LatencyIgnore)
  assert.equal(policy.latencyBucket(false, true, true), policy.LatencyOpponent)
  assert.equal(policy.latencyBucket(false, false, true), policy.LatencyEmber)

  assert.equal(policy.replayAction(false, false), policy.ReplayLocalPolicy)
  assert.equal(policy.replayAction(true, false), policy.ReplayAdvance)
  assert.equal(policy.replayAction(false, true), policy.ReplayAdvance)

  assert.deepEqual(
    policy.evaluatePositionAgreement(true, true, true, true),
    { is_tied: true, count_position: false, opp_agrees: false, ember_agrees: false, greedy_agrees: false }
  )
  assert.deepEqual(
    policy.evaluatePositionAgreement(false, true, false, true),
    { is_tied: false, count_position: true, opp_agrees: true, ember_agrees: false, greedy_agrees: true }
  )
})

test('score.cjs replays and scores an offline arena match using compiled Fari policy', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'fari-checkers-score-'))
  const logPath = path.join(dir, 'control.jsonl')
  try {
    execFileSync(process.execPath, ['arena.cjs', 'random', '2', logPath], {
      cwd: __dirname,
      stdio: 'pipe',
    })
    const out = execFileSync(process.execPath, ['score.cjs', logPath], {
      cwd: __dirname,
      encoding: 'utf8',
    })
    const report = JSON.parse(out)
    assert.equal(report.model, 'random')
    assert.equal(report.route, 'local')
    assert.equal(report.games, 2)
    assert.equal(report.wins.ember + report.wins.opponent + report.wins.draw, 2)
    assert.ok(report.positions + report.tied > 0)
    assert.ok(report.timing.ember.count > 0)
    assert.equal(report.retries, 0)
    assert.equal(report.cost, 0)
    assert.ok(report.agreement.ember <= report.positions)
    assert.ok(report.agreement.greedy <= report.positions)
    assert.ok(report.agreement.opponent <= report.positions)
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
})

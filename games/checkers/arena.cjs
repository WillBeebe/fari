// Evaluation host only. All live play and rule enforcement run in compiled Fari.
'use strict'
const fs = require('node:fs')
const { performance } = require('node:perf_hooks')
const create = require('./build/test.cjs')
const opponent = process.argv[2]
const games = Number(process.argv[3] || 4)
const selection = {
  jev: ['decisions', 'typesafe/jev-1.14.0'],
  gemini: ['decisions', 'gemini-decision-2'],
  random: ['local', 'random']
}
if (!Object.hasOwn(selection, opponent) || ![2,4,6,8].includes(games)) {
  throw Error('Usage: node arena.cjs [gemini|jev|random] [2|4|6|8]')
}
const [route, model] = selection[opponent]
if (route !== 'local' && !process.env.ADA_API_KEY) throw Error('Set ADA_API_KEY for online play')
const path = process.argv[4] || './build/' + opponent + '.jsonl'
const fd = fs.openSync(path, 'wx')
const record = obj => fs.writeSync(fd, JSON.stringify(obj) + '\n')
const sideName = side => side > 0 ? 'red' : 'ivory'
const square = i => 'abcdefgh'[i%8] + (8 - Math.floor(i/8))
const from = code => Math.floor(code / 64)
function describe(g, code) {
  const a = from(code), b = code % 64
  const take = g.jump(a,b) ? ' jumps ' + square((a+b)/2) + ' to ' : ' to '
  return square(a) + take + square(b) + (g.crown(a,b,g.toMove()) ? ' (crown)' : '')
}
const instruction = 'Choose the best legal move to WIN English checkers for the side to move. Red advances toward rank 8, ivory toward rank 1. Men step or jump diagonally forward. Kings move both ways. Jumps compulsory, keep jumping with the same piece until done or crowned. Win by leaving no legal moves. Avoid giving up pieces to forced replies.'
let cost = 0, calls = 0
async function choose(g, moves, random) {
  const state = { turn:sideName(g.toMove()), red:[], ivory:[], redKings:[], ivoryKings:[] }
  for (let i = 0; i < 64; i++) {
    const p = g.piece(i)
    if (p) state[sideName(p) + (Math.abs(p) === 2 ? 'Kings' : '')].push(square(i))
  }
  const criteria = {}
  for (let i=moves.length-1;i>0;--i) {
    const j = Math.floor(random() * (i+1))
    ;[moves[i],moves[j]] = [moves[j],moves[i]]
  }
  moves.forEach((m,i)=> { criteria['m'+i] = describe(g,m) })
  if (route === 'local') return {move:moves[0]}
  const payload = {model, state, questions:{move:{type:'choice', instructions:instruction, criteria}}}
  const start = performance.now()
  for (let attempt=1; attempt<=2; ++attempt) {
    if (++calls > 300 || cost >= 0.25) throw Error('Request or spending limit reached')
    let response
    try {
      response = await fetch('https://ada.containerlabs.io/v1/decisions', {
        method:'POST', redirect:'error', signal:AbortSignal.timeout(20000),
        headers:{'Content-Type':'application/json',Authorization:'Bearer '+process.env.ADA_API_KEY},
        body:JSON.stringify(payload)
      })
    } catch (e) {
      if (attempt===1 && e.name==='TimeoutError') continue
      throw e
    }
    const data = await response.json()
    if (!response.ok) throw Error('Ada HTTP '+response.status+' '+(data.error?.code || 'error')+' '+(data.error?.message || '').slice(0,125))
    if (data.model!==model) throw Error('Unexpected serving model')
    const answer = data.answers?.move?.choice
    const ms = performance.now()-start
    if (typeof answer !== 'string' || !Object.hasOwn(criteria, answer)) throw Error('No legal choice returned')
    const billed = data.usage?.cost_usd
    if (!Number.isFinite(billed) || billed < 0) throw Error('Missing charge receipt')
    cost += billed
    return {move:moves[Number(answer.slice(1))], ms, billed, served:data.model, order:moves, attempt}
  }
}
async function main() {
  record({model, route, games})
  for (let n=0; n<games; ++n) {
    const g = create(), remote = n%2 ? -1 : 1
    const opening = [null,44*64+35,40*64+33,46*64+39][Math.floor(n/2)]
    let seed = 12345 + n
    const random = () => (seed = seed * 16807 % 2147483647)/2147483647
    record({game:n, remote, opening})
    if (opening !== null && !g.advance(from(opening),opening%64)) throw Error('Opening')
    for (let t=0; !g.result() && t<500; ++t) {
      const moves = Array.from({length:g.options()},(_,i)=>g.moveAt(i))
      const side = g.toMove()
      const forced = moves.length === 1
      let choice
      if (forced) choice = {move:moves[0]}
      else if (side === remote) choice = await choose(g,moves,random)
      else {
        const start = performance.now()
        if (!g.playBoth()) throw Error('Local player failed')
        choice = {move:g.previous(), ms:performance.now()-start}
      }
      const code = choice.move
      if (!moves.includes(code) || ((forced || side === remote) && !g.advance(from(code), code%64))) throw Error('Illegal move')
      record({side,forced,...choice})
    }
    if (!g.result()) throw Error('Unfinished game')
    record({result:g.result()})
    console.log(model,n+1,'as',sideName(remote),g.result()===3?'draw':g.result()===remote?'won':'lost',g.position(),'turns',calls,'calls',cost.toFixed(6),'USD')
  }
}
main().catch(e => {console.error(e.message,e.cause?.code || ''); process.exitCode=1})

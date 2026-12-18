'use strict'
const assert = require('node:assert/strict')
const create = require('./build/tell.cjs')
let data = null
Object.defineProperty(globalThis,'localStorage',{value:{
  getItem:()=>data, setItem:(_,v)=>{data=v}, removeItem:()=>{data=null}
}})
const players=64, rounds=32
function trial(task) {
  const bins = Array.from({length:rounds},()=>Array(9).fill(0))
  let bytes=0
  for(let id=0;id<players;id++) {
    let seed = 780113 + id * 23879
    const roll = n => Math.floor((seed=seed*16807%2147483647)/2147483647*n)
    const motif = Array.from({length:8},()=>roll(3))
    const favorite = id%3
    data = null
    for(let r=0;r<rounds;r++) {
      const bin = bins[r]
      const agent = create()
      assert.equal(agent.observed(),r*12)
      for(let i=0;i<12;i++) {
        const picks = [0,1,2].map(m=>agent.nextPick(m))
        const probs = [0,1,2].map(m=>[0,1,2].map(k=>agent.chance(m,k)))
        const fresh = roll(3)
        const current = task==='switch' && r>=rounds/2 ? (favorite+1)%3 : favorite
        let actual
        if(task==='noise') actual=fresh
        else if(task==='motif') actual=roll(10)===0 ? fresh : motif[i%8]
        else actual=roll(10)<7 ? current : (current+1+roll(2))%3
        for(let m=0;m<3;m++) {
          assert.ok(Math.abs(probs[m].reduce((a,b)=>a+b)-1)<1e-10)
          bin[m]+=Number(actual===picks[m])
          bin[m+3]-=Math.log(probs[m][actual])
          if(i===0)bin[m+6]+=Number(actual===picks[m])
        }
        assert.equal(agent.chooseMove(actual),1)
        assert.equal(agent.previous(0),picks[0])
        assert.equal(agent.previous(1),picks[1])
      }
      bytes=Math.max(bytes,Buffer.byteLength(data))
    }
  }
  function range(start,end) {
    const n=(end-start)*players*12
    const total=bins.slice(start,end).reduce((a,b)=>a.map((x,k)=>x+b[k]),Array(9).fill(0))
    return {n,correct:total.slice(0,3),accuracy:total.slice(0,3).map(v=>+(100*v/n).toFixed(2)),
      log_loss:total.slice(3,6).map(v=>+(v/n).toFixed(5)),opening_accuracy:total.slice(6).map(v=>+(1200*v/n).toFixed(2))}
  }
  return {maxBytes:bytes,overall:range(0,32),first:range(0,1),established:range(8,16),switchRound:range(16,17),last:range(24,32)}
}
const report={order:['adaptive','six','history'],players,rounds}
for(const task of ['favorite','motif','switch','noise']) report[task]=trial(task)
console.log(JSON.stringify(report,null,2))

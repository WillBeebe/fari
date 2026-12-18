// Exercise the generated machine only. No choice is supplied before prediction.
'use strict'
const assert = require('node:assert/strict')
const create = require('./build/tell.cjs')
const disk = new Map()
Object.defineProperty(globalThis, 'localStorage', {configurable:true, value:{
  getItem:k=>disk.get(k)??null, setItem:(k,v)=>disk.set(k,v), removeItem:k=>disk.delete(k)
}})
const g = create()
assert.equal(g.stored(),1)
assert.equal(g.observed(),0)
for (const invalid of [-1,.3,3]) assert.equal(g.chooseMove(invalid),0)
for (let i=0;i<12;i++) {
  const predicted = g.nextPick(0)
  assert.equal(g.chooseMove((predicted+1)%3),1)
  assert.equal(g.previous(0), predicted)
}
assert.equal(g.chooseMove(1),0)
assert.equal(g.total(0),0)
const reopened = create()
assert.equal(reopened.count(),0)
assert.equal(reopened.observed(),12)
reopened.forget()
assert.equal(reopened.observed(),12)
reopened.review(1)
reopened.forget()
assert.equal(create().observed(),0)
assert.equal(disk.size,0)
for (let j=0;j<4;j++) {
  const game = create()
  for(let i=0;i<12;i++) game.chooseMove(1)
}
assert.equal(create().nextPick(0),1)
assert.equal(create().nextPick(1),0)
assert.ok(create().chance(2,1)>.8)
assert.ok(create().chance(0,1)>create().chance(1,1))
const key = Array.from(disk.keys())[0]
disk.set(key, JSON.stringify(Array(128).fill(-1)))
assert.equal(create().observed(),0)
disk.set(key, 'oops')
assert.equal(create().observed(),0)
delete globalThis.localStorage
const tab = create()
assert.equal(tab.stored(),0)
assert.equal(tab.chooseMove(2),1)
assert.equal(tab.observed(),1)
console.log('Tell tests passed')

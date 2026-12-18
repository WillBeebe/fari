// Convert verified numeric move logs into data declarations for the Fari scene.
'use strict'
const fs = require('node:fs')
const lines = fs.readFileSync(process.argv[2],'utf8').trim().split('\n').map(line=>JSON.parse(line))
const run = lines.shift()
const titles = {'gemini-decision-2':1, 'typesafe/jev-1.14.0':2, random:3}
if (!Object.hasOwn(titles,run.model) || !Number.isInteger(run.games) || run.games<2 || run.games>8) throw Error('Unknown match')
const tape=[], times=[], bounds=[0], sides=[]
function add(move,ms) {
  if (!Number.isInteger(move) || move<0 || move>=4096 || !Number.isSafeInteger(ms)) throw Error('Invalid action')
  tape.push(move)
  times.push(ms)
}
for (const line of lines) {
  if ('game' in line) {
    if (![1,-1].includes(line.remote)) throw Error('Missing player')
    sides.push(line.remote)
    if (line.opening!==null) add(line.opening,-2)
  } else if ('result' in line) bounds.push(tape.length)
  else add(line.move,line.forced ? -1 : Math.round((line.ms || 0)*1000))
}
if (bounds.length!==run.games+1 || sides.length!==run.games) throw Error('Incomplete match')
console.log('state matches = '+run.games)
console.log('state rival = '+titles[run.model])
console.log('state ready = 0')
const arrays={tape,times,bounds,sides}
for (const [name,values] of Object.entries(arrays)) console.log('state '+name+'['+values.length+']')
console.log('fn readLog()\n    when !ready')
for (const [name,values] of Object.entries(arrays)) {
  values.forEach((v,i)=>console.log('        set '+name+'('+i+') = '+v))
}
console.log('        set ready = 1\n    end\nend')

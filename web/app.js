'use strict'
const $ = id => document.getElementById(id)
const canvas = $('screen'), ctx = canvas.getContext('2d', {alpha:false})
const pointer = $('cursor')
let cursor, cursorSeq = 0, displayWidth, displayHeight
const coarse = matchMedia('(any-pointer: coarse)').matches || navigator.maxTouchPoints > 0
const mobile = coarse && matchMedia('(pointer: coarse), (hover: none)').matches
const workspace = $('workspace')
let rotated = false
const linkKey = location.hash.slice(1)
let socket, token, timer, toastTimer, frames, started, latency, audio, nextSound, game = false
let endMessage, decoding = Promise.resolve(), privacy = false
const qualityByMode = {desktop:0, game:1}
$('address').textContent = location.host

let pendingMove, moveTimer
const motion = new DataView(new ArrayBuffer(9))
function sendMotion(type,x,y,seq) {
  if (!token || socket?.readyState !== WebSocket.OPEN) return
  motion.setUint8(0,type === 'track' ? 1 : 2)
  motion.setInt16(1,x)
  motion.setInt16(3,y)
  motion.setUint32(5,seq)
  socket.send(motion.buffer)
}
function flushMove() {
  if (!pendingMove) return
  clearTimeout(moveTimer)
  const move = pendingMove
  pendingMove = null
  sendMotion(move.type,move.x,move.y,move.seq)
}
function send(type, data = {}) {
  if (pendingMove && ['button','key','release','wheel','screen'].includes(type)) flushMove()
  if (socket?.readyState === WebSocket.OPEN && (token || type === 'ready'))
    socket.send(JSON.stringify({type, ...data}))
}
function toast(text) {
  $('toast').textContent = text
  $('toast').hidden = false
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => $('toast').hidden = true, 3200)
}
function pressed(id, value) {
  $(id).setAttribute('aria-pressed', String(value))
}
function disconnect() {
  release()
  socket?.close()
}
$('connect').onclick = () => {
  if (socket) return disconnect()
  $('title').textContent = '正在连接'
  $('description').textContent = '等待主机响应…'
  $('connect').textContent = '取消连接'
  endMessage = '连接中断，请检查网络和主机是否在线。'
  socket = new WebSocket('wss://' + location.host + '/connect')
  socket.onopen = () => send('ready', {text:linkKey,split:true,h264:!!window.VideoDecoder,opus:!!window.AudioDecoder})
  socket.binaryType = 'arraybuffer'
  socket.onmessage = event => {
    if (typeof event.data === 'string') return receive(JSON.parse(event.data))
    play(event.data)
  }
  socket.onclose = () => {
    videoSocket?.close()
    videoSocket = null
    resetDecoder()
    clearInterval(timer)
    release()
    socket = null
    token = ''
    cursorSeq = 0
    cursor = null
    drawPointer()
    if (privacy) endMessage = '连接已结束。断线不会关闭主机屏保和静音，可重连后关闭，或在主机双按 Enter。'
    privacyState(false)
    mute()
    document.exitPointerLock?.()
    if (document.fullscreenElement) document.exitFullscreen()
    $('desk').hidden = $('panel').hidden = true
    $('welcome').hidden = false
    $('title').textContent = '连接已结束'
    $('description').textContent = endMessage
    $('connect').textContent = '重新连接'
    $('text').value = ''
    $('files').replaceChildren()
    ctx.clearRect(0, 0, canvas.width, canvas.height)
  }
}
$('disconnect').onclick = disconnect
window.addEventListener('pagehide', disconnect)

let videoSocket, decoder, decodeTimer, pendingFrames = 0, videoFormat = ''
function openVideo() {
  const current = socket
  const video = videoSocket = new WebSocket('wss://' + location.host + '/video')
  video.binaryType = 'arraybuffer'
  video.onopen = () => video.send(JSON.stringify({type:'video',text:token}))
  video.onclose = () => { if (current === socket) disconnect() }
  video.onmessage = event => {
    if (video !== videoSocket) return
    decoding = decoding.then(() => {
      if (video === videoSocket) return showFrame(event.data)
    })
  }
}
function resetDecoder() {
  clearTimeout(decodeTimer)
  if (decoder?.state === 'configured') decoder.close()
  decoder = null
  while (pendingFrames > 0) { pendingFrames--; send('ack') }
}
function fallbackVideo() {
  resetDecoder()
  send('jpeg')
}
function paint(image, width, height, x=0, y=0) {
  if (canvas.width !== width || canvas.height !== height) {
    canvas.width = width
    canvas.height = height
    fit()
  }
  ctx.drawImage(image,x,y)
  frames++
}
function decodeVideo(bytes) {
  // Annex B access units. Use the SPS profile/level from this encoder.
  let key = false, codec
  for (let i=2;i+4<bytes.length;i++) {
    if (bytes[i] !== 0 || bytes[i+1] !== 0 || bytes[i+2] !== 1) continue
    const type = bytes[i+3] & 31
    if (type === 7) codec = 'avc1.' + Array.from(bytes.subarray(i+4,i+7),v=>v.toString(16).padStart(2,'0')).join('')
    if (type === 5) key = true
    if (type === 1 || key) break
  }
  if (key && codec) resetDecoder()
  pendingFrames++
  try {
    if (!decoder) {
      if (!key || !codec) return fallbackVideo()
      const screen = bytes[1]
      const d = decoder = new VideoDecoder({
        output(frame) {
          try {
            if (decoder !== d) return
            if (screen === +$('monitor').value) paint(frame,frame.displayWidth,frame.displayHeight)
            pendingFrames--
            send('ack')
            if (!pendingFrames) clearTimeout(decodeTimer)
          } finally {frame.close()}
        },
        error() {if (decoder === d) fallbackVideo()}
      })
      decoder.configure({codec,optimizeForLatency:true})
    }
    if (pendingFrames === 1) decodeTimer = setTimeout(fallbackVideo,1500)
    decoder.decode(new EncodedVideoChunk({type:key?'key':'delta',timestamp:Math.round(performance.now()*1000),data:bytes.subarray(2)}))
  } catch { fallbackVideo() }
}
async function showFrame(data) {
  const bytes = new Uint8Array(data)
  if (bytes[1] !== +$('monitor').value) return send('ack')
  videoFormat = bytes[0] === 4 ? 'H.264' : bytes[0] === 3 ? 'PNG' : 'JPEG'
  if (bytes[0] === 4) return decodeVideo(bytes)
  resetDecoder()
  const current = socket
  try {
    const patch = bytes[0] === 3
    const header = new DataView(data)
    const bitmap = await createImageBitmap(new Blob([bytes.subarray(patch ? 10 : 2)], {type:patch ? 'image/png' : 'image/jpeg'}))
    if (current === socket && bytes[1] === +$('monitor').value) {
      if (patch) paint(bitmap,header.getUint16(2),header.getUint16(4),header.getUint16(6),header.getUint16(8))
      else paint(bitmap,bitmap.width,bitmap.height)
    }
    bitmap.close()
  } catch { if (current === socket) {send('refresh'); toast('画面解码失败，正在重新获取画面')} }
  finally { if (current === socket) send('ack') }
}

function receive(m) {
  switch (m.type) {
    case 'busy': endMessage = '主机已有设备连接，请稍后再试。'; break
    case 'connected':
      token = m.token
      privacyState(!!m.private)
      videoFormat = ''
      openVideo()
      endMessage = '已断开。主机程序重启后，请使用新的专属链接。'
      $('name').textContent = m.text
      $('welcome').hidden = true
      $('desk').hidden = false
      layout()
      $('monitor').replaceChildren()
      for (let i=0;i<m.screens;i++) $('monitor').add(new Option('屏幕 ' + (i+1), i))
      $('monitor').disabled = m.screens < 2
      game = false
      $('quality').value = qualityByMode.desktop
      if (qualityByMode.desktop) $('quality').onchange()
      $('zoom').value = 0
      pressed('game', false)
      $('pad').hidden = true
      $('mouseButtons').hidden = !coarse
      shortcuts(false)
      if (privacy) toast('主机仍在显示屏保并静音，点「声音」恢复收听')
      else if (coarse) toast('滑动移鼠标，轻点左击，长按后滑动拖动')
      frames = 0
      latency = '–'
      started = performance.now()
      $('stats').textContent = '已连接'
      timer = setInterval(() => {
        const now = performance.now()
        const rate = frames ? Math.round(1000*frames/(now-started)) + ' fps' : '静止'
        $('stats').textContent = rate + (workspace.classList.contains('rails') ? '\n' : ' · ') + latency + ' ms'
        $('resolution').textContent = canvas.width + ' × ' + canvas.height + ' ' + videoFormat + (audioFormat ? ' / ' + audioFormat : '')
        frames = 0
        started = now
        send('ping', {text:String(now)})
      }, 1000)
      fit()
      canvas.focus()
      break
    case 'cursor':
      if (m.cursor.screen !== +$('monitor').value) break
      // Keep local motion ahead of delayed host coordinates. Shape changes
      // still matter during continuous motion, e.g. when a game hides it.
      if (!cursor || m.cursor.seq === cursorSeq) cursor = m.cursor
      else cursor.shape = m.cursor.shape
      drawPointer()
      break
    case 'pong': latency = Math.round(performance.now() - Number(m.text)); break
    case 'clip': $('text').value = m.text || ''; toast('已读取到文本框'); break
    case 'privacy':
      privacyState(!!m.private)
      toast(privacy ? '主机已显示屏保并静音' : '隐私屏保已关闭，主机已恢复')
      break
    case 'audioError': privacyState(!!m.private); mute(); toast(m.text); break
    default:
      if (!token) endMessage = m.text
      else toast(m.text)
  }
}

function outside(c) {
  return c.x < 0 || c.y < 0 || c.x >= c.width || c.y >= c.height
}
function drawPointer() {
  pointer.hidden = !cursor || cursor.shape === 'hidden' || outside(cursor)
  if (pointer.hidden) return
  if (pointer.dataset.shape !== cursor.shape) pointer.dataset.shape = cursor.shape
  const x = cursor.x * displayWidth / cursor.width
  const y = cursor.y * displayHeight / cursor.height
  pointer.style.transform = `translate3d(${x}px,${y}px,0)`
}
function movePointer(type, x, y) {
  // Use the exact same deltas for the local prediction and for Windows.
  const delta = n => Math.sign(n) * Math.min(2000, type === 'track' ? Math.round(Math.abs(n)) : Math.trunc(Math.abs(n)))
  x = delta(x)
  y = delta(y)
  if (cursor && (type === 'track' || !outside(cursor))) {
    if (outside(cursor)) {
      cursor.x = Math.floor(cursor.width/2)
      cursor.y = Math.floor(cursor.height/2)
    }
    cursor.x = Math.max(0, Math.min(cursor.width-1, cursor.x+x))
    cursor.y = Math.max(0, Math.min(cursor.height-1, cursor.y+y))
    drawPointer()
  }
  // Coalesce only when writes are backed up. Preserve per-event rounding
  // and never let a click or key transition overtake pending movement.
  cursorSeq = (cursorSeq+1) >>> 0
  if (!pendingMove && !socket?.bufferedAmount) return sendMotion(type,x,y,cursorSeq)
  if (pendingMove && (pendingMove.type !== type || Math.abs(pendingMove.x+x)>2000 || Math.abs(pendingMove.y+y)>2000 || pendingMove.x*x<0 || pendingMove.y*y<0)) flushMove()
  if (!pendingMove) {
    pendingMove = {type,x:0,y:0}
    moveTimer = setTimeout(flushMove,4)
  }
  pendingMove.x += x
  pendingMove.y += y
  pendingMove.seq = cursorSeq
  if (!socket.bufferedAmount) flushMove()
}
// Keep the fullscreen element untransformed. Rotate its contents only when
// the device still reports a portrait viewport (including locked iPhones).
function layout() {
  if (!mobile || $('desk').hidden) return
  const {clientWidth:w,clientHeight:h} = $('desk')
  const turn = h > w
  if (turn !== rotated) release()
  rotated = turn
  workspace.classList.add('mobile')
  workspace.classList.toggle('rotated',turn)
  workspace.classList.toggle('rails',Math.max(w,h) > Math.min(w,h)*1.45 || Math.min(w,h) < 520)
  workspace.classList.toggle('compact',Math.min(w,h)<310)
  workspace.style.width = turn ? h+'px' : ''
  workspace.style.height = turn ? w+'px' : ''
}
if (mobile) new ResizeObserver(layout).observe($('desk'))
function fit() {
  const {clientWidth:w, clientHeight:h} = $('stage')
  const scale = +$('zoom').value/devicePixelRatio || Math.min(w/canvas.width, h/canvas.height)
  displayWidth = canvas.width*scale
  displayHeight = canvas.height*scale
  canvas.style.width = displayWidth + 'px'
  canvas.style.height = displayHeight + 'px'
  drawPointer()
  $('resolution').textContent = canvas.width + ' × ' + canvas.height
}
$('zoom').onchange = () => {
  fit()
  const view = $('viewport')
  view.scrollTo((view.scrollWidth-view.clientWidth)/2, (view.scrollHeight-view.clientHeight)/2)
  panel(false)
}
canvas.oncontextrestored = () => send('refresh')
new ResizeObserver(fit).observe($('stage'))
function shortcuts(show) {
  $('shortcuts').hidden = !show
  pressed('switchKeys', show)
}
function panel(show) {
  release()
  $('panel').hidden = !show
  if (show) {
    $('toast').hidden = true
    listFiles()
  }
  else canvas.focus()
}
$('tools').onclick = () => panel($('panel').hidden)
$('close').onclick = () => panel(false)
$('typing').onclick = () => {panel(true); $('text').focus()}
$('switchKeys').onclick = () => shortcuts($('shortcuts').hidden)
$('monitor').onchange = () => {
  release()
  resetDecoder()
  ctx.clearRect(0,0,canvas.width,canvas.height)
  cursor = null
  drawPointer()
  send('screen', {value:+$('monitor').value,seq:++cursorSeq})
}
$('quality').onchange = () => {
  const value = +$('quality').value
  qualityByMode[game ? 'game' : 'desktop'] = value
  send('quality', {value})
}
$('game').onclick = () => {
  panel(false)
  game = !game
  pressed('game', game)
  $('pad').hidden = !game
  $('quality').value = qualityByMode[game ? 'game' : 'desktop']
  $('quality').onchange()
  $('zoom').value = 0
  fit()
  $('mouseButtons').hidden = game || !coarse
  shortcuts(false)
  if (!game) document.exitPointerLock?.()
  toast(game ? '游戏模式 · 滑动转向，长按按键操作' : '触控板模式 · 滑动移动鼠标')
}
$('full').onclick = async () => {
  try {
    if (document.fullscreenElement) await document.exitFullscreen()
    else await $('desk').requestFullscreen()
  } catch {toast('此浏览器不支持全屏')}
}
document.onfullscreenchange = async () => {
  $('full').textContent = document.fullscreenElement ? '退出' : '全屏'
  if (!mobile) return
  release()
  try {
    if (document.fullscreenElement) await window.screen.orientation?.lock?.('landscape')
    else window.screen.orientation?.unlock?.()
  } catch { /* Layout rotation remains active when native locking is unavailable. */ }
  layout()
}
$('lock').onclick = async () => {
  panel(false)
  try {await canvas.requestPointerLock()} catch {toast('浏览器不支持或未允许鼠标锁定')}
}
document.onpointerlockchange = () => {release(); if (document.pointerLockElement) toast('按 Esc 退出鼠标锁定')}
let audioDecoder, audioStamp = 0, audioFormat = ''
function mute() {
  if (audioDecoder?.state === 'configured') audioDecoder.close()
  audioDecoder = null
  audioFormat = ''
  audio?.close()
  audio = null
  pressed('sound', false)
}
function privacyState(enabled) {
  privacy = enabled
  pressed('privacy', enabled)
  pressed('tools', enabled)
  $('tools').textContent = enabled ? '隐私' : '工具'
  $('privacy').textContent = enabled ? '关闭隐私屏保' : '开启隐私屏保'
  $('privacyHint').textContent = enabled
    ? '屏保和主机静音将在断线后保持。点上方按钮关闭，或在主机双按 Enter 恢复。'
    : '主机显示图片并静音，断线后仍保持。在主机双按 Enter 可恢复桌面。'
  $('privacy').disabled = $('sound').disabled = false
}
async function enableSound() {
  try {
    audio ??= new AudioContext({latencyHint:'interactive'})
    await audio.resume()
    if (!audio || audio.state !== 'running') throw Error()
    nextSound = 0
    pressed('sound', true)
    return true
  } catch {mute(); toast('浏览器无法播放声音'); return false}
}
$('sound').onclick = async () => {
  if (audio) mute()
  else if (!await enableSound()) return
  send('audio', {down:!!audio})
}
$('privacy').onclick = async () => {
  $('privacy').disabled = $('sound').disabled = true
  if (!privacy && !audio) await enableSound()
  if (!token) return
  $('privacy').textContent = privacy ? '正在恢复主机…' : '正在开启隐私屏保…'
  send('privacy', {down:!!audio, private:!privacy})
}
function play(data) {
  if (!audio || audio.state !== 'running') return
  if (new Uint8Array(data)[0] === 5) {
    try {
      if (!audioDecoder) {
        const d = audioDecoder = new AudioDecoder({
          output(frame) {
            try {
              if (audioDecoder !== d || audio?.state !== 'running') return
              const buffer = audio.createBuffer(2,frame.numberOfFrames,frame.sampleRate)
              for (let i=0;i<2;i++) frame.copyTo(buffer.getChannelData(i),{planeIndex:i,format:'f32-planar'})
              scheduleAudio(buffer)
            } catch {send('pcm')} finally {frame.close()}
          },
          error() {if (audioDecoder === d) send('pcm')}
        })
        d.configure({codec:'opus',sampleRate:48000,numberOfChannels:2})
      }
      audioFormat = 'Opus'
      audioDecoder.decode(new EncodedAudioChunk({type:'key',timestamp:audioStamp+=10000,data:new Uint8Array(data,2)}))
    } catch {send('pcm')}
    return
  }
  audioFormat = 'PCM'
  const samples = new Int16Array(data,2)
  if (!samples.length) return
  const buffer = audio.createBuffer(2,samples.length/2,48000)
  for (let channel=0;channel<2;channel++) {
    const out = buffer.getChannelData(channel)
    for (let i=0;i<out.length;i++) out[i] = samples[i*2+channel]/32768
  }
  scheduleAudio(buffer)
}
function scheduleAudio(buffer) {
  if (nextSound > audio.currentTime+.08) return
  const src = audio.createBufferSource()
  src.buffer = buffer
  src.connect(audio.destination)
  if (nextSound < audio.currentTime+.005) nextSound = audio.currentTime+.025
  src.start(nextSound)
  nextSound += buffer.duration
}

const button = (button,down) => send('button',{button,down})
const key = (key,down) => send('key',{key,down})
const touches = new Map()
const view = $('viewport')
// The trackpad handles taps and multi-touch itself. Suppress compatibility
// clicks and the browser's long-press recognizer within the viewport.
view.addEventListener('touchstart', e => {
  if (e.cancelable) e.preventDefault()
}, {passive:false})
let hold, moved = false, scrolling = false, dragging = false
function finishDrag() {
  clearTimeout(hold)
  if (!dragging) return
  dragging = false
  view.classList.remove('dragging')
  button(0,false)
}
function release() {
  finishDrag()
  touches.clear()
  moved = scrolling = false
  document.querySelectorAll('.held').forEach(el => el.classList.remove('held'))
  send('release')
}
window.addEventListener('blur',release)
document.addEventListener('visibilitychange',release)
for (const event of ['keydown','keyup']) window.addEventListener(event, e => {
  if (!token || !$('panel').hidden || e.isComposing) return
  if (e.key === 'Escape' && document.pointerLockElement) return
  if (e.target.tagName === 'BUTTON' && ['Enter',' '].includes(e.key)) return
  e.preventDefault()
  const sides = {ShiftLeft:160,ShiftRight:161,ControlLeft:162,ControlRight:163,AltLeft:164,AltRight:165}
  key(sides[e.code] || e.keyCode,event==='keydown')
})
$('desk').oncontextmenu = e => {if (!$('panel').contains(e.target)) e.preventDefault()}
view.onpointerdown = e => {
  if (!$('panel').hidden) {panel(false); return}
  canvas.focus({preventScroll:true})
  if (!document.pointerLockElement) view.setPointerCapture(e.pointerId)
  if (e.pointerType === 'mouse') {button(e.button,true); return}
  touches.set(e.pointerId,e)
  if (game) return
  if (touches.size > 1) {
    finishDrag()
    scrolling = true
    return
  }
  if ($('mouseButtons').querySelector('.held')) {moved=true;return}
  hold = setTimeout(() => {
    dragging = moved = true
    view.classList.add('dragging')
    button(0,true)
  }, 420)
}
view.onpointermove = e => {
  if (!$('panel').hidden) return
  if (e.pointerType === 'mouse') {
    if (e.movementX || e.movementY)
      movePointer(document.pointerLockElement || game ? 'relative':'track',rotated ? e.movementY : e.movementX,rotated ? -e.movementX : e.movementY)
    return
  }
  const old = touches.get(e.pointerId)
  if (!old) return
  const dx = e.clientX-old.clientX, dy = e.clientY-old.clientY
  const x = rotated ? dy : dx, y = rotated ? -dx : dy
  if (game) movePointer('relative',x*2,y*2)
  else if (scrolling && touches.size < 2) return
  else if (scrolling && +$('zoom').value) view.scrollBy(-x/touches.size,-y/touches.size)
  else if (scrolling) send('wheel',{value:Math.round(3*y/touches.size)})
  else {
    if (!moved && Math.hypot(x,y)<5) return
    clearTimeout(hold)
    moved = true
    const speed = Math.min(4, 1.3 + Math.hypot(x,y)/10)
    movePointer('track',x*speed,y*speed)
  }
  touches.set(e.pointerId,e)
}
view.onpointerup = e => {
  if (e.pointerType === 'mouse') {button(e.button,false);return}
  if (!touches.delete(e.pointerId)) return
  finishDrag()
  if (!game && !scrolling && !moved) {
    button(0,true)
    button(0,false)
  }
  if (!touches.size) moved = scrolling = false
}
view.onpointercancel = release
view.onlostpointercapture = e => {
  if (touches.has(e.pointerId)) release()
}
view.onwheel = e => {e.preventDefault();send('wheel',{value:-Math.sign(e.deltaY)*120})}
for (const el of document.querySelectorAll('[data-key],[data-button]')) {
  const change = down => {
    el.classList.toggle('held',down)
    if (el.dataset.key) key(+el.dataset.key,down)
    else button(+el.dataset.button,down)
  }
  el.onpointerdown = e => {
    e.preventDefault()
    if (el.closest('#mouseButtons') && touches.size) {
      finishDrag()
      moved = true
    }
    el.setPointerCapture(e.pointerId)
    change(true)
  }
  el.onpointerup = el.onpointercancel = () => change(false)
  el.onlostpointercapture = () => {if (el.classList.contains('held')) change(false)}
}

$('read').onclick = () => send('readClip')
$('write').onclick = () => send('writeClip',{text:$('text').value})
$('type').onclick = () => {
  const text = $('text').value
  if (new TextEncoder().encode(text).length>4096) return toast('单次键入上限为 4 KB')
  send('text',{text})
  panel(false)
}
async function files(name='', body) {
  const res = await fetch('/files?name='+encodeURIComponent(name),{
    method:body?'POST':'GET',body,headers:{Authorization:'Bearer '+token}
  })
  if (!res.ok) throw Error(await res.text())
  return res
}
async function listFiles() {
  try {
    const names = await (await files()).json()
    $('files').textContent = names.length ? '' : '传输文件夹暂无文件'
    for (const name of names) {
      const el = document.createElement('button')
      el.textContent = '下载 · '+name
      el.onclick = async () => {
        el.disabled = true
        try {
          const a = document.createElement('a')
          a.href = URL.createObjectURL(await (await files(name)).blob())
          a.download = name
          a.click()
          setTimeout(() => URL.revokeObjectURL(a.href),30000)
        } catch (err) {toast(err.message)}
        finally {el.disabled = false}
      }
      $('files').append(el)
    }
  } catch (err) {toast(err.message)}
}
$('refresh').onclick = listFiles
$('upload').onclick = () => $('file').click()
$('file').onchange = async () => {
  const file = $('file').files[0]
  if (!file) return
  $('file').value = ''
  if (file.size>256*1024*1024) return toast('文件超过 256 MB')
  $('upload').disabled = true
  $('upload').textContent = '正在上传…'
  try {await files(file.name,file);toast('上传完成');await listFiles()}
  catch (err) {toast(err.message)}
  finally {$('upload').disabled=false;$('upload').textContent='上传文件至主机 · 最大 256 MB'}
}

window.addEventListener('hashchange', () => location.reload())
if (linkKey) $('connect').click()
else $('connect').hidden = true

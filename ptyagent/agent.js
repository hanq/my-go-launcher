// pty-agent：node-pty 终端代理（每会话一个进程）
//
// 协议（stdin/stdout JSON Lines）：
//   入：{"op":"start","file":"...","cmdline":"...","cwd":"...","env":["K=V",...],"cols":80,"rows":24}
//       {"op":"write","d":"<base64>"}     // 按键流
//       {"op":"resize","cols":80,"rows":24}
//       {"op":"kill"}
//   出：{"ev":"started","pid":123}
//       {"ev":"out","d":"<base64>"}        // 终端输出（原始字节，含 VT 序列）
//       {"ev":"exit","code":0}             // shell 退出
//       {"ev":"error","msg":"..."}
//
// conpty.node / conpty/conpty.dll / conpty/OpenConsole.exe 与本文件同目录
// （来自 microsoft/terminal + node-pty，MIT；VS Code 终端同款组件）。

'use strict';
const net = require('net');
const fs = require('fs');
const path = require('path');
const readline = require('readline');

const native = require(path.join(__dirname, 'conpty.node'));

let term = null;      // { pty, fd, conin, conout }
let inFd = null;      // conin 写入端 fd
let outSock = null;   // conout 读取端 socket

function send(obj) {
  try { process.stdout.write(JSON.stringify(obj) + '\n'); } catch (e) { /* 管道关闭 */ }
}

function cleanupAndExit(code) {
  try { if (outSock) outSock.destroy(); } catch (e) {}
  try { if (inFd !== null) fs.closeSync(inFd); } catch (e) {}
  process.exit(code);
}

function start(msg) {
  const pipeName = 'gl-pty-' + process.pid + '-' + Date.now();
  // useConptyDll=true：走 conpty.dll（OpenConsole 宿主），不依赖系统 conhost
  term = native.startProcess(msg.file, msg.cols | 0, msg.rows | 0, false, pipeName, false, true);

  // conout：连接命名管道读取终端输出（无编码 → Buffer → base64 原样转发）
  outSock = new net.Socket();
  outSock.on('data', (buf) => send({ ev: 'out', d: buf.toString('base64') }));
  outSock.on('error', (e) => send({ ev: 'error', msg: String((e && e.message) || e) }));
  outSock.connect(term.conout);

  // conin：以写方式打开命名管道，后续按键流写入
  inFd = fs.openSync(term.conin, 'w');

  // connect：附加 PSEUDOCONSOLE 并拉起 shell；退出回调上报退出码
  const cmdline = msg.cmdline || msg.file;
  const r = native.connect(term.pty, cmdline, msg.cwd || '', msg.env || [], true, (code) => {
    send({ ev: 'exit', code: code });
    cleanupAndExit(0);
  });
  send({ ev: 'started', pid: r && r.pid });
}

const rl = readline.createInterface({ input: process.stdin, terminal: false });
rl.on('line', (line) => {
  if (!line.trim()) return;
  let msg;
  try { msg = JSON.parse(line); } catch (e) { return; }
  try {
    switch (msg.op) {
      case 'start':
        start(msg);
        break;
      case 'write':
        if (inFd !== null && msg.d) fs.writeSync(inFd, Buffer.from(msg.d, 'base64'));
        break;
      case 'resize':
        if (term) native.resize(term.pty, msg.cols | 0, msg.rows | 0, true);
        break;
      case 'kill':
        try { if (term) native.kill(term.pty, true); } catch (e) {}
        break;
      default:
        break;
    }
  } catch (e) {
    send({ ev: 'error', msg: String((e && e.message) || e) });
  }
});
rl.on('close', () => {           // Go 端关闭 stdin：清理并退出
  try { if (term) native.kill(term.pty, true); } catch (e) {}
  cleanupAndExit(0);
});
process.on('exit', () => {
  try { if (term) native.kill(term.pty, true); } catch (e) {}
});

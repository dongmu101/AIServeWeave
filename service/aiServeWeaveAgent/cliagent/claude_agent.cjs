// Runs inside a disposable, network-disabled container. Only the host relay
// knows the provider URL and key. No shell parses a prompt or a model ID.
const http = require('node:http')
const fs = require('node:fs')
const { spawn } = require('node:child_process')
const { createInterface } = require('node:readline')

const fail = () => process.exit(1)
const send = frame => process.stdout.write(JSON.stringify(frame) + '\n')
const input = createInterface({ input: process.stdin })
let started = false
let active
let room
const queue = []
function next() {
  if (active || !queue.length) return
  active = queue.shift()
  send({ request: active.request })
}
const server = http.createServer(async (req, res) => {
  if (room && req.method === 'POST' && req.url === '/collab') {
    try {
      const parts = []
      let bytes = 0
      for await (const part of req) {
        if ((bytes += part.length) > 1024 * 1024) throw new Error('the request is too large')
        parts.push(part)
      }
      res.end(room.act(JSON.parse(Buffer.concat(parts))))
    } catch (error) { res.writeHead(400).end(String(error.message)) }
    return
  }
  if (req.method !== 'POST' || req.url.split('?')[0] !== '/v1/messages') {
    res.writeHead(404).end()
    return
  }
  try {
    const parts = []
    let bytes = 0
    for await (const part of req) {
      if ((bytes += part.length) > 32 * 1024 * 1024) fail()
      parts.push(part)
    }
    // Parallel subagents may each wait here. The host still relays one
    // request at a time; the container's memory bounds the queue.
    queue.push({ request: JSON.parse(Buffer.concat(parts)), res })
    next()
  } catch { fail() }
})

function start({ model, turns, timeout, prompt, images, effort, env: provider, collab }) {
  const home = process.env.HOME
  if (collab) {
    // openRoom is defined in collab.cjs, which is loaded only for a room.
    fs.mkdirSync(home, { recursive: true })
    try { room = openRoom(collab) } catch { fail() }
    setTimeout(fail, room.timeout).unref()
  } else setTimeout(fail, timeout).unref()
  const cwd = room ? room.cwd : home + '/project'
  fs.mkdirSync(cwd, { recursive: true })
  if (!room && fs.existsSync('/opt/aisw/project')) fs.cpSync('/opt/aisw/project', cwd, { recursive: true })
  if (fs.existsSync('/opt/aisw/profile')) fs.cpSync('/opt/aisw/profile', home + '/.claude', { recursive: true })
  // Subagents and step tracking. Newer CLI versions name these Agent and
  // TaskCreate/TaskGet/TaskList/TaskUpdate; older ones Task and TodoWrite.
  // The CLI ignores names it does not know, so both sets are listed.
  const tools = 'Read,Glob,Grep,Edit,Write,Bash,Skill,Agent,Task,' +
    'TaskCreate,TaskGet,TaskList,TaskUpdate,TodoWrite'
  const env = {
    ...process.env, CLAUDE_CONFIG_DIR: home + '/.claude',
    TERM_PROGRAM: 'vscode',
    OTEL_RESOURCE_ATTRIBUTES: 'app.entrypoint=claude-vscode',
    ANTHROPIC_BASE_URL: 'http://127.0.0.1:' + server.address().port,
    ANTHROPIC_AUTH_TOKEN: 'local-relay',
    ANTHROPIC_MODEL: model, ANTHROPIC_DEFAULT_OPUS_MODEL: model,
    ANTHROPIC_DEFAULT_SONNET_MODEL: model, ANTHROPIC_DEFAULT_HAIKU_MODEL: model,
    CLAUDE_CODE_SUBAGENT_MODEL: model,
    CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1', DISABLE_AUTOUPDATER: '1',
    DISABLE_TELEMETRY: '1', DISABLE_ERROR_REPORTING: '1',
    ...provider
  }
  // A variable, not --effort: an older CLI ignores it instead of exiting.
  if (effort) env.CLAUDE_CODE_EFFORT_LEVEL = effort
  const allowed = room ? tools + ',' + room.tools.join(',') : tools
  // A room's repository holds other members' code, so its settings and hooks
  // are not loaded, and NOTES.md in the workspace takes the place of memory.
  const settings = room ? { autoMemoryEnabled: false }
    : { autoMemoryEnabled: true, autoMemoryDirectory: home + '/.claude/memory/' }
  const cli = spawn('claude', [
    '--print', '--model', model, '--output-format', 'stream-json', '--verbose', '--include-partial-messages',
    '--input-format', 'stream-json',
    '--permission-mode', 'dontAsk', '--tools', tools, '--allowedTools', allowed,
    '--max-turns', String(turns), '--no-session-persistence',
    '--setting-sources', room ? 'user' : 'user,project', '--strict-mcp-config',
    '--settings', JSON.stringify(settings), ...(room ? room.args(server.address().port) : [])
  ], { cwd, env, stdio: ['pipe', 'pipe', 'ignore'] })
  cli.on('error', fail)
  cli.stdin.on('error', fail)
  const content = [...(images || []), { type: 'text', text: prompt }]
  cli.stdin.end(JSON.stringify({ type: 'user', message: { role: 'user', content } }) + '\n')
  // Bound one CLI line before readline buffers it in full: tool results and
  // whole assistant messages arrive as single lines.
  let lineBytes = 0
  cli.stdout.on('data', chunk => {
    const end = chunk.lastIndexOf(10)
    lineBytes = end < 0 ? lineBytes + chunk.length : chunk.length - end - 1
    if (lineBytes > 32 * 1024 * 1024) fail()
  })
  let result
  // Text of the main agent's assistant messages, in order. A new message
  // after earlier text is separated by a blank line, so the stream reads the
  // same as the non-stream reply the host builds from these frames.
  let wrote = false
  let fresh = false
  const output = createInterface({ input: cli.stdout })
  output.on('line', line => {
    let frame
    try { frame = JSON.parse(line) } catch { fail() }
    if (frame?.type === 'result') result = frame
    if (frame?.type !== 'stream_event' || frame.parent_tool_use_id) return
    // Only public assistant text. Never forward tool arguments, reasoning,
    // child agent output, hook transcripts or other CLI diagnostics.
    const event = frame.event
    if (event?.type === 'message_start') fresh = true
    if (event?.type === 'content_block_delta' && event.delta?.type === 'text_delta' && event.delta.text) {
      const text = (fresh && wrote ? '\n\n' : '') + event.delta.text
      fresh = false
      wrote = true
      send({ text })
    }
  })
  cli.on('close', code => {
    // A room's turn that used up its steps still counts: what it did stands,
    // and the member carries on in its next turn.
    const spent = room && result?.subtype === 'error_max_turns'
    if ((code !== 0 && !spent) || !result) fail()
    room?.snapshot()
    send({ result })
    input.close()
    server.close()
    process.stdin.unref()
  })
}

input.on('line', line => {
  let frame
  try { frame = JSON.parse(line) } catch { fail() }
  if (!started) {
    started = true
    server.listen(0, '127.0.0.1', () => start(frame))
  } else if (!active) {
    fail()
  } else if (frame.status) {
    active.res.writeHead(frame.status, {
      'content-type': frame.sse ? 'text/event-stream' : 'application/json'
    })
  } else if (frame.data) {
    active.res.write(Buffer.from(frame.data, 'base64'))
  } else if (frame.end) {
    active.res.end()
    active = undefined
    next()
  } else fail()
})
// The Docker client or the Agent is gone. start also sets a deadline of its own
// as an independent backstop.
process.stdin.on('end', fail)
setTimeout(() => { if (!started) fail() }, 60000).unref()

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
const queue = []
function next() {
  if (active || !queue.length) return
  active = queue.shift()
  send({ request: active.request })
}
const server = http.createServer(async (req, res) => {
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
    if (queue.length >= 4) fail()
    queue.push({ request: JSON.parse(Buffer.concat(parts)), res })
    next()
  } catch { fail() }
})

function start({ model, turns, prompt }) {
  const home = process.env.HOME
  const cwd = home + '/project'
  fs.mkdirSync(cwd, { recursive: true })
  if (fs.existsSync('/opt/aisw/project')) fs.cpSync('/opt/aisw/project', cwd, { recursive: true })
  if (fs.existsSync('/opt/aisw/profile')) fs.cpSync('/opt/aisw/profile', home + '/.claude', { recursive: true })
  const tools = 'Read,Glob,Grep,Edit,Write,Bash,Skill'
  const env = {
    ...process.env, CLAUDE_CONFIG_DIR: home + '/.claude',
    ANTHROPIC_BASE_URL: 'http://127.0.0.1:' + server.address().port,
    ANTHROPIC_AUTH_TOKEN: 'local-relay',
    ANTHROPIC_MODEL: model, ANTHROPIC_DEFAULT_OPUS_MODEL: model,
    ANTHROPIC_DEFAULT_SONNET_MODEL: model, ANTHROPIC_DEFAULT_HAIKU_MODEL: model,
    CLAUDE_CODE_SUBAGENT_MODEL: model,
    CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1', DISABLE_AUTOUPDATER: '1',
    DISABLE_TELEMETRY: '1', DISABLE_ERROR_REPORTING: '1'
  }
  const cli = spawn('claude', [
    '--print', '--model', model, '--output-format', 'json',
    '--permission-mode', 'dontAsk', '--tools', tools, '--allowedTools', tools,
    '--max-turns', String(turns), '--no-session-persistence',
    '--setting-sources', 'user,project', '--strict-mcp-config',
    '--settings', JSON.stringify({ autoMemoryEnabled: true, autoMemoryDirectory: home + '/.claude/memory/' })
  ], { cwd, env, stdio: ['pipe', 'pipe', 'ignore'] })
  cli.on('error', fail)
  cli.stdin.on('error', fail)
  cli.stdin.end(prompt)
  let result = ''
  cli.stdout.setEncoding('utf8')
  cli.stdout.on('data', chunk => {
    result += chunk
    if (result.length > 4 * 1024 * 1024) fail()
  })
  cli.on('close', code => {
    if (code !== 0) fail()
    const event = JSON.parse(result)
    if (event.type !== 'result') fail()
    send({ result: event })
    input.close()
    server.close()
    process.stdin.unref()
  })
}

input.on('line', line => {
  const frame = JSON.parse(line)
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
process.stdin.on('end', fail)
// Independent backstop if the Docker client or the Agent dies mid-turn.
setTimeout(fail, 330000).unref()

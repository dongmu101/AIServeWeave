// The collaboration side of claude_agent.cjs, loaded before it for one turn of
// a room member. It runs in the same network-disabled container, with the
// member's own volume at /workspace. Nothing here is trusted by the host: the
// Agent and the control plane check every action again.
function openRoom({ member, system, members, tasks, code, limit, timeout, seed }) {
  const fs = require('node:fs')
  const path = require('node:path')
  const crypto = require('node:crypto')
  const { execFileSync } = require('node:child_process')
  const root = '/workspace'
  const repo = root + '/repo'
  const inbox = root + '/inbox'
  const state = root + '/.collab'
  const outbox = state + '/outbox'
  const maxFile = 64 * 1024 * 1024
  fs.rmSync(outbox, { recursive: true, force: true })
  for (const dir of [repo, inbox, outbox]) fs.mkdirSync(dir, { recursive: true })

  const git = (args, options) => execFileSync('git', args, {
    cwd: repo, stdio: ['ignore', 'pipe', 'ignore'], timeout: 120000, maxBuffer: 16 * 1024 * 1024, encoding: 'utf8',
    env: { PATH: process.env.PATH, HOME: process.env.HOME, GIT_TERMINAL_PROMPT: '0', ...options }
  }).trim()
  const quiet = run => { try { return run() } catch { return '' } }

  // Code arrives as bundles named code~<member>.bundle and becomes that
  // member's remote-tracking branches. A bundle under the member's own name
  // restores its branches after its workspace moved.
  if (!fs.existsSync(repo + '/.git')) git(['init', '-b', 'main'])
  git(['config', 'user.name', member])
  git(['config', 'user.email', member + '@collab.invalid'])
  const empty = () => !quiet(() => git(['rev-parse', '--verify', 'HEAD']))
  const arrived = []
  for (const name of fs.readdirSync(inbox)) {
    const from = /^code~(.+)\.bundle$/.exec(name)?.[1]
    if (!from) continue
    const file = inbox + '/' + name
    const own = from === member
    if (!own || empty()) {
      const refs = own ? '+refs/heads/*:refs/heads/*' : '+refs/heads/*:refs/remotes/' + from + '/*'
      try {
        git(['fetch', '--quiet', '--update-head-ok', '--no-tags', file, refs])
        if (own) quiet(() => git(['reset', '--hard', '--quiet']))
        else arrived.push(from)
      } catch { continue } // left in the inbox for the member to look at
    }
    fs.rmSync(file, { force: true })
  }
  if (empty()) {
    // Everyone starts from the same history: the human's code if there is any.
    const refs = quiet(() => git(['for-each-ref', '--format=%(refname:lstrip=2)', 'refs/remotes'])).split('\n').filter(Boolean)
    const rank = ref => (ref.startsWith('human/') ? 0 : 2) + (/\/(main|master)$/.test(ref) ? 0 : 1)
    const base = refs.filter(ref => !ref.endsWith('/uncommitted')).sort((a, b) => rank(a) - rank(b))[0]
    if (base) quiet(() => git(['checkout', '--quiet', '-B', 'main', '--no-track', base]))
  }

  // The workspace has no disk quota of its own, so its size is watched. One
  // already over the limit may still be cleaned up, but not grow.
  const usage = () => Number(quiet(() => execFileSync('du', ['-sk', root], { encoding: 'utf8', timeout: 60000, stdio: ['ignore', 'pipe', 'ignore'] })).split('\t')[0]) * 1024
  const ceiling = Math.max(limit, usage())
  const watch = setInterval(() => {
    if (usage() > ceiling) {
      send({ failed: 'workspace_full' })
      process.exit(1)
    }
  }, 15000)
  watch.unref()

  const known = new Set(tasks)
  let added = 0
  let files = 0
  let count = 0
  const refuse = message => { throw new Error(message) }

  function outgoing(source, kind, name) {
    const id = kind + '-' + (++files)
    const target = outbox + '/' + id
    fs.copyFileSync(source, target)
    const hash = crypto.createHash('sha256')
    const fd = fs.openSync(target, 'r')
    const buffer = Buffer.alloc(1 << 20)
    let size = 0
    for (let n; (n = fs.readSync(fd, buffer)) > 0; size += n) hash.update(buffer.subarray(0, n))
    fs.closeSync(fd)
    return { id, name, kind, size, sha256: hash.digest('hex') }
  }

  // Each call is checked against the room as it was when the turn began, so
  // the member learns of a mistake now rather than on its next turn.
  function act({ tool, input }) {
    const action = { type: tool, to: '', task: 0, title: '', text: '', depends_on: [] }
    const string = (key, max) => {
      const value = input[key]
      if (value === undefined || value === null) return ''
      if (typeof value !== 'string') refuse(key + ' must be a string')
      if (Buffer.byteLength(value) > max) refuse(key + ' is longer than ' + max + ' bytes')
      return value
    }
    const number = value => {
      if (!Number.isInteger(value) || !(known.has(value) || (value < 0 && -value <= added))) refuse('there is no task ' + value)
      return value
    }
    action.text = string('text', 16384)
    action.title = string('title', 800)
    action.to = string('to', 128)
    if (action.to === 'all' || action.to === 'everyone') action.to = ''
    if (action.to && !members.includes(action.to)) refuse('no member is called ' + action.to + '; members are ' + members.join(', '))
    if (action.to === member && tool !== 'add_task') refuse('that is you')
    if (count >= 48) refuse('this turn has asked for too much already; stop here')
    let done = 'Recorded. It takes effect when your turn ends.'
    switch (tool) {
      case 'send': case 'ask_human':
        if (!action.text.trim()) refuse('text is required')
        break
      case 'take': case 'done': case 'drop':
        action.task = number(input.task)
        break
      case 'handoff':
        action.task = number(input.task)
        if (!action.to) refuse('to is required')
        break
      case 'add_task':
        if (!action.title.trim() || [...action.title].length > 200) refuse('a title of at most 200 characters is required')
        action.depends_on = (input.depends_on || []).map(number)
        added++
        done = 'Recorded. Until your turn ends, refer to this task as ' + -added + '.'
        break
      case 'attach': {
        const file = fs.realpathSync(path.resolve(repo, string('path', 4096)))
        const info = fs.statSync(file)
        if (!file.startsWith(root + '/') || file.startsWith(state + '/') || !info.isFile()) refuse('only a file inside /workspace can be attached')
        if (info.size > maxFile) refuse('the file is larger than 64 MiB')
        const name = path.basename(file)
        if (Buffer.byteLength(name) > 255) refuse('the file name is too long')
        action.file = outgoing(file, 'attachment', name)
        break
      }
      default: refuse('unknown tool')
    }
    count++
    send({ action })
    return done
  }

  // At the end of a turn the member's branches leave as one bundle, with work
  // it did not commit on a branch called uncommitted. The name is a digest of
  // the branches, and code is the one the room already has: nothing is sent
  // when nothing changed since then.
  function snapshot() {
    clearInterval(watch)
    const head = quiet(() => git(['rev-parse', '--verify', 'HEAD']))
    quiet(() => git(['update-ref', '-d', 'refs/heads/uncommitted']))
    const index = process.env.HOME + '/collab-index'
    const env = { GIT_INDEX_FILE: index }
    quiet(() => {
      fs.rmSync(index, { force: true })
      if (head) git(['read-tree', 'HEAD'], env)
      git(['add', '--all'], env)
      const tree = git(['write-tree'], env)
      const clean = head ? git(['rev-parse', 'HEAD^{tree}']) === tree : !git(['ls-files'], env)
      if (clean) return
      const when = head ? git(['show', '-s', '--format=%ct +0000', 'HEAD']) : '0 +0000'
      const commit = git(['commit-tree', tree, ...(head ? ['-p', head] : []), '-m', 'uncommitted work of ' + member],
        { GIT_AUTHOR_DATE: when, GIT_COMMITTER_DATE: when })
      git(['update-ref', 'refs/heads/uncommitted', commit])
    })
    const refs = () => quiet(() => git(['for-each-ref', '--format=%(objectname) %(refname)', 'refs/heads']))
    const digest = () => crypto.createHash('sha256').update(refs()).digest('hex').slice(0, 32)
    const file = process.env.HOME + '/code.bundle'
    const bundle = () => {
      fs.rmSync(file, { force: true })
      git(['bundle', 'create', '--quiet', file, '--branches'])
      return fs.statSync(file).size <= maxFile
    }
    if (!refs() || digest() === code) return
    try {
      if (!bundle()) {
        // Usually build output that is not ignored; the commits still go.
        git(['update-ref', '-d', 'refs/heads/uncommitted'])
        if (!refs() || digest() === code || !bundle()) return
      }
      send({ action: { type: 'attach', file: outgoing(file, 'snapshot', digest() + '.bundle') } })
    } catch { /* the member's own workspace still has everything */ }
  }

  const script = process.env.HOME + '/collab-mcp.cjs'
  fs.writeFileSync(script, seed)
  return {
    cwd: repo, timeout, act, snapshot,
    args: port => [
      '--append-system-prompt', system,
      '--mcp-config', JSON.stringify({ mcpServers: { collab: { command: 'node', args: [script, String(port)] } } })
    ],
    tools: ['take', 'done', 'drop', 'handoff', 'add_task', 'send', 'attach', 'ask_human'].map(name => 'mcp__collab__' + name)
  }
}

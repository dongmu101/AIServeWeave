// A stdio MCP server with the collaboration tools. It holds no state: every
// call goes to the runner in the same container over loopback.
const http = require('node:http')
const { createInterface } = require('node:readline')
const port = Number(process.argv[2])
const text = description => ({ type: 'string', description })
const task = { type: 'integer', description: 'The task number on the board, or the negative number add_task gave you this turn.' }
const tool = (name, description, properties, required) =>
  ({ name, description, inputSchema: { type: 'object', properties, required, additionalProperties: false } })
const tools = [
  tool('take', 'Start a task you were asked to take or that is assigned to you.', { task, text: text('Optional: how you will do it.') }, ['task']),
  tool('done', 'Finish a task you hold.', { task, text: text('The result: what was done, where it is, how it was checked.') }, ['task', 'text']),
  tool('drop', 'Give a task back so that someone else can take it.', { task, text: text('Why.') }, ['task', 'text']),
  tool('handoff', 'Pass a task you hold to another member, who gets a turn and does the next step.',
    { task, to: text('The member who continues.'), text: text('What they should do next and what they need to know.') }, ['task', 'to', 'text']),
  tool('add_task', 'Put new work on the board.', {
    title: text('What is to be done, in one line.'), text: text('Details and what counts as done.'),
    to: text('Optional: the member it is for. Leave out to let anyone take it.'),
    depends_on: { type: 'array', items: { type: 'integer' }, description: 'Optional: tasks that must be done first.' }
  }, ['title']),
  tool('send', 'Write a message. Named members get a turn to answer; a message to everyone wakes nobody.',
    { to: text('A member, or leave out for everyone.'), text: text('The message.') }, ['text']),
  tool('attach', 'Share a file from your workspace. Your committed code is shared by itself and needs no attaching.',
    { path: text('A path inside /workspace; relative paths start at /workspace/repo.'), to: text('Optional: the member it is for.'), text: text('Optional: what it is.') }, ['path']),
  tool('ask_human', 'Ask the human something only they can decide. Your work waits for the answer.', { text: text('The question.') }, ['text'])
]
const reply = (id, body) => process.stdout.write(JSON.stringify({ jsonrpc: '2.0', id, ...body }) + '\n')

function call(name, input) {
  return new Promise(resolve => {
    const failed = { content: [{ type: 'text', text: 'The tool is unavailable.' }], isError: true }
    const req = http.request({ host: '127.0.0.1', port, path: '/collab', method: 'POST' }, res => {
      let body = ''
      res.setEncoding('utf8').on('data', part => { body += part }).on('end', () => {
        resolve({ content: [{ type: 'text', text: body }], isError: res.statusCode !== 200 })
      })
    })
    req.on('error', () => resolve(failed))
    req.end(JSON.stringify({ tool: name, input: input || {} }))
  })
}

createInterface({ input: process.stdin }).on('line', async line => {
  let message
  try { message = JSON.parse(line) } catch { return }
  const { id, method, params } = message
  if (id === undefined) return
  if (method === 'initialize') {
    reply(id, { result: { protocolVersion: params?.protocolVersion || '2025-06-18', capabilities: { tools: {} }, serverInfo: { name: 'collab', version: '1' } } })
  } else if (method === 'tools/list') reply(id, { result: { tools } })
  else if (method === 'tools/call') reply(id, { result: await call(params?.name, params?.arguments) })
  else if (method === 'ping') reply(id, { result: {} })
  else reply(id, { error: { code: -32601, message: 'method not found' } })
})

import { spawn } from 'node:child_process'
import { tmpdir } from 'node:os'

const child = spawn('go', ['run', '.'], {
  stdio: 'inherit',
  env: { ...process.env, GOTMPDIR: tmpdir() },
})

child.on('error', (error) => {
  console.error(`[walle] failed to start go run: ${error.message}`)
  process.exit(1)
})

child.on('exit', (code, signal) => {
  if (signal) process.kill(process.pid, signal)
  else process.exit(code ?? 1)
})

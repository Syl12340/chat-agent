// The independent shell worker admits one command at a time by default; a
// second concurrent call is rejected with HTTP 503 "shell worker is busy".
// Turn that transport text into a clear status for the job and sandbox panels.
export const SHELL_WORKER_BUSY_TEXT = '沙箱正在执行其他命令，请稍候重试'

export function shellErrorText(message: string | undefined | null): string {
  const text = message ?? ''
  return /shell worker is busy/i.test(text) ? SHELL_WORKER_BUSY_TEXT : text
}

// 由 Python 从前端目录通过标准输入启动；仅向父进程的私有管道交付本站会话。
const { chromium } = require('@playwright/test')

async function login() {
  const origin = process.argv[2]
  if (process.stdout.isTTY || process.argv[1] !== '-' || process.env.CI) {
    throw new Error('仅允许由本机联合验收脚本调用')
  }
  const browser = await chromium.launch({ channel: 'msedge', headless: false })
  try {
    const context = await browser.newContext()
    const page = await context.newPage()
    await page.goto(`${origin}/api/v1/auth/login`, { waitUntil: 'commit' })
    await page.waitForURL(`${origin}/`, { timeout: 180000 })
    const cookies = await context.cookies(origin)
    const session = cookies.filter(c =>
      c.domain === 'blog.localhost' && c.secure && c.httpOnly &&
      (c.name === '__Host-blog-session' || c.name.startsWith('__Host-blog-session-'))
    )
    process.stdout.write(JSON.stringify(Object.fromEntries(session.map(c => [c.name, c.value]))))
  } finally {
    await browser.close()
  }
}

login().catch(error => {
  // 浏览器异常可能包含带授权码的完整 URL。
  process.stderr.write(error instanceof Error ? 'Edge 登录失败\n' : '登录中断\n')
  process.exitCode = 1
})

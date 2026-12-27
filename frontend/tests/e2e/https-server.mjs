import { readFileSync } from "node:fs"
import { join } from "node:path"
import { build, preview } from "vite"

// 复用本机网关的受信任证书。只在回环地址提供页面，不代理到真实业务服务。
const directory = process.env["BLOG_TLS_DIR"]
if (!directory) throw new Error("请按 docs/infrastructure/apisix.md 设置 BLOG_TLS_DIR，并信任 blog.localhost 证书")
const options = {
  host: "127.0.0.1",
  port: 4173,
  strictPort: true,
  https: {
    cert: readFileSync(join(directory, "blog.localhost.pem")),
    key: readFileSync(join(directory, "blog.localhost-key.pem")),
  },
}

// 普通验收不加载 Vite 开发客户端；测试入口不进入 T13 使用的生产 dist。
if (process.argv[2] === "e2e") {
  const outDir = ".vite/e2e"
  await build({
    build: {
      outDir,
      target: "es2022",
      rollupOptions: {
        input: ["index.html", "t6-showcase.html", "t8-home.html", "tests/e2e/author/index.html"],
      },
    },
  })
  await preview({ build: { outDir }, preview: options })
} else {
  await preview({ preview: options })
}

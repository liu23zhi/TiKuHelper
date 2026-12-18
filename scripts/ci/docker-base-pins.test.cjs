const {test}=require('node:test')
const assert=require('node:assert/strict')
const fs=require('node:fs'),path=require('node:path')
const root=process.env.TIKU_PROJECT_ROOT||path.resolve(__dirname,'../..')
const source=fs.readFileSync(path.join(root,'Dockerfile'),'utf8')
const {checksums, packageRun, elasticRun} = require('./docker-runtime-contract.cjs')
const expected={
  "node:26-alpine": "sha256:6bd9ab43c0ec0190ca7b2d193906cb8b7edf6e7f4afa43ddeccd6452710bffb5",
  "golang:1.27.4": "sha256:5f1b98fa02fe396ebce2a0227a0e08309e11792915b9dd2e1f71053d7e7e6666",
  "ubuntu:24.04": "sha256:b70dd3c4c01054b2d52f59986b17a9b070612a0a8eee1bc8a8dde885bd120e18"
}
const froms=source.split(/\r?\n/).filter(line=>/^FROM /i.test(line))
for(const [i,[tag,digest]] of Object.entries(expected).entries()) {
 test('Docker base retains '+tag+' at the verified multiarch index digest',()=>{
  assert.equal(froms.length,3)
  const expectedSuffix=i===0?' AS builder1':i===1?' AS builder2':''
  assert.equal(froms[i],'FROM '+tag+'@'+digest+expectedSuffix)
  assert.match(digest,/^sha256:[0-9a-f]{64}$/)
  assert.ok(!/--platform/i.test(froms[i]),'preserve platform selection, do not narrow to amd64 leaf')
 })
}
// A pin update must not change any executable instruction. Unlike hashing comments and
// line wrapping, this diff names the exact changed stage/command. The reviewed contract
// includes the frontend check before go build, the fail-closed tool option and runtime.
const approvedInstructions = [
  [
    "WORKDIR /build",
    "COPY ./web .",
    "RUN npm ci && npm run build"
  ],
  [
    "ENV GO111MODULE=on  CGO_ENABLED=0  GOOS=linux",
    "WORKDIR /build",
    "ADD go.mod go.sum ./",
    "RUN go mod download",
    "COPY . .",
    "COPY --from=builder1 /build/dist ./cmd/adapter-service/dist",
    "RUN test -f cmd/adapter-service/dist/index.html  && grep -q 'id=\"app\"' cmd/adapter-service/dist/index.html  && echo \"嵌入前端产物：$(find cmd/adapter-service/dist -type f | wc -l) 个文件\"",
    "RUN go build -ldflags \"-s -w -extldflags '-static'\" -o tiku-adapter ./cmd/adapter-service  && go build -ldflags \"-s -w\" -o container-gateway ./cmd/container-gateway"
  ],
  [
    "ENV TZ=Asia/Shanghai TIKU_BUNDLED=1",
    packageRun,
    "ARG TARGETARCH",
    elasticRun,
    "COPY --from=builder2 /build/tiku-adapter /app/tiku-adapter",
    "COPY --from=builder2 /build/container-gateway /app/container-gateway",
    "RUN mkdir -p /app/nginx-extra /etc/nginx/ssl /usr/share/nginx/html /var/log/nginx /run/tiku-gateway",
    "ARG WITH_USEREXAM_TOOL=1",
    "RUN --mount=type=bind,source=tools/userexam-crypto/dist,target=/src,ro  if [ \"$WITH_USEREXAM_TOOL\" = \"1\" ]; then  test -s /src/userexam-crypto.exe || {  echo \"缺少脱机工具：请先运行 tools/userexam-crypto/build-exe.ps1 生成 dist/userexam-crypto.exe，\" >&2;  echo \"或显式声明 --build-arg WITH_USEREXAM_TOOL=0 以跳过内嵌（管理台会如实显示未部署）。\" >&2;  exit 1;  };  mkdir -p /app && cp /src/userexam-crypto.exe /app/userexam-crypto.exe  && chmod 0755 /app/userexam-crypto.exe;  else  echo \"WITH_USEREXAM_TOOL=0：跳过内嵌脱机工具，管理台将显示「未部署脱机工具」。\" >&2;  fi",
    "ENV USEREXAM_TOOL_PATH=/app/userexam-crypto.exe",
    "RUN mkdir -p /app/data",
    "EXPOSE 8060 8680 9043",
    "WORKDIR /app",
    "VOLUME [\"/app/data\"]",
    "HEALTHCHECK --interval=30s --timeout=15s --start-period=30s --retries=3 CMD [\"/app/container-gateway\", \"--healthcheck\"]",
    "ENTRYPOINT [\"/app/container-gateway\"]"
  ]
]
test('pinned stages retain their reviewed build, embed and runtime instructions in order', () => {
 const stages = []
 const logical = source.replace(/^\s*#.*$/gm, '').replace(/\\\r?\n[ \t]*/g, ' ')
 for (const line of logical.split(/\r?\n/).map(s => s.trim()).filter(Boolean)) {
  if (/^FROM /i.test(line)) stages.push([])
  else { assert.ok(stages.length, 'instruction before first stage'); stages.at(-1).push(line) }
 }
 assert.deepEqual(stages, approvedInstructions)
})

test('both bundled ES archives have distinct SHA-512 pins and stay off the exposed port list', () => {
  assert.notEqual(checksums.amd64, checksums.arm64)
  for (const [arch, pin] of Object.entries(checksums)) {
    assert.match(pin, /^[0-9a-f]{128}$/)
    assert.ok(source.includes(arch + ') arch=' + (arch === 'amd64' ? 'x86_64' : 'aarch64') + '; sha=' + pin))
  }
  assert.doesNotMatch(source, /^EXPOSE .*\b(?:8061|9200|9300)\b/m)
})

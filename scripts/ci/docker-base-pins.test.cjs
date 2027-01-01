const {test}=require('node:test')
const assert=require('node:assert/strict')
const fs=require('node:fs'),path=require('node:path')
const root=process.env.TIKU_PROJECT_ROOT||path.resolve(__dirname,'../..')
const source=fs.readFileSync(path.join(root,'Dockerfile'),'utf8')
const {checksums, packageRun, elasticRun} = require('./docker-runtime-contract.cjs')
const expected=[
  {tag:"node:26-alpine",digest:"sha256:6bd9ab43c0ec0190ca7b2d193906cb8b7edf6e7f4afa43ddeccd6452710bffb5",prefix:"",suffix:" AS builder1"},
  {tag:"golang:1.27.4",digest:"sha256:5f1b98fa02fe396ebce2a0227a0e08309e11792915b9dd2e1f71053d7e7e6666",prefix:"",suffix:" AS builder2"},
  {tag:"ubuntu:24.04",digest:"sha256:b70dd3c4c01054b2d52f59986b17a9b070612a0a8eee1bc8a8dde885bd120e18",prefix:"--platform=linux/amd64 ",suffix:" AS userexam-builder"},
  {tag:"ubuntu:24.04",digest:"sha256:b70dd3c4c01054b2d52f59986b17a9b070612a0a8eee1bc8a8dde885bd120e18",prefix:"",suffix:""}
]
const froms=source.split(/\r?\n/).filter(line=>/^FROM /i.test(line))
for(const [i,base] of expected.entries()) {
 test('Docker stage '+(i+1)+' pins '+base.tag+' at the verified index digest',()=>{
  assert.equal(froms.length,expected.length)
  assert.equal(froms[i],'FROM '+base.prefix+base.tag+'@'+base.digest+base.suffix)
  assert.match(base.digest,/^sha256:[0-9a-f]{64}$/)
  if(i===2) assert.match(froms[i],/^FROM --platform=linux\/amd64 /,'only the Wine Windows-tool builder is fixed to amd64')
  else assert.ok(!/--platform/i.test(froms[i]),'preserve platform selection for the main image and Go/Web builders')
 })
}
// A pin update must not change any executable instruction. Unlike hashing comments and
// line wrapping, this diff names the exact changed stage/command. The reviewed contract
// includes the frontend check before go build, Wine tool compilation and runtime.
const approvedInstructions = [
  [
    "WORKDIR /build",
    "COPY ./web .",
    "RUN npm ci",
    "ARG VUE_APP_SOURCE_REVISION",
    "RUN npm run build"
  ],
  [
    "ENV GO111MODULE=on  CGO_ENABLED=0  GOOS=linux",
    "WORKDIR /build",
    "ADD go.mod go.sum ./",
    "RUN go mod download",
    "COPY . .",
    "RUN rm -rf ./cmd/adapter-service/dist",
    "COPY --from=builder1 /build/dist ./cmd/adapter-service/dist",
    "RUN test -f cmd/adapter-service/dist/index.html  && grep -q 'id=\"app\"' cmd/adapter-service/dist/index.html  && echo \"嵌入前端产物：$(find cmd/adapter-service/dist -type f | wc -l) 个文件\"",
    "RUN go build -ldflags \"-s -w -extldflags '-static'\" -o tiku-adapter ./cmd/adapter-service  && go build -ldflags \"-s -w\" -o container-gateway ./cmd/container-gateway"
  ],
  [
    "ENV DEBIAN_FRONTEND=noninteractive  WINEPREFIX=/opt/wineprefix  WINEARCH=win64  WINEDEBUG=-all  WINEDLLOVERRIDES=mscoree,mshtml=  PYTHONUTF8=1",
    "RUN dpkg --add-architecture i386  && apt-get update  && apt-get install -y --no-install-recommends ca-certificates curl xvfb xauth wine wine64 wine32  && rm -rf /var/lib/apt/lists/*",
    "COPY scripts/build-userexam-exe-wine.sh /build/scripts/",
    "COPY tools/userexam-crypto/userexam_crypto.py tools/userexam-crypto/userexam_crypto.spec tools/userexam-crypto/requirements.txt tools/userexam-crypto/requirements-build.txt /build/tools/userexam-crypto/",
    "RUN bash /build/scripts/build-userexam-exe-wine.sh"
  ],
  [
    "ENV TZ=Asia/Shanghai TIKU_BUNDLED=1",
    packageRun,
    "ARG TARGETARCH",
    elasticRun,
    "COPY --from=builder2 /build/tiku-adapter /app/tiku-adapter",
    "COPY --from=builder2 /build/container-gateway /app/container-gateway",
    "RUN mkdir -p /app/nginx-extra /etc/nginx/ssl /usr/share/nginx/html /var/log/nginx /run/tiku-gateway",
    "COPY --from=userexam-builder /build/tools/userexam-crypto/dist/userexam-crypto.exe /app/userexam-crypto.exe",
    "RUN test -s /app/userexam-crypto.exe && chmod 0755 /app/userexam-crypto.exe",
    "ENV USEREXAM_TOOL_PATH=/app/userexam-crypto.exe",
    "ENV SCRIPT_LEASE_END_UDP_ADDR=:8062",
    "RUN mkdir -p /app/data",
    "EXPOSE 8060 8680 9043 8062/udp",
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

test('Windows tool is compiled from source inside Docker, not copied from the host', () => {
  assert.doesNotMatch(source, /WITH_USEREXAM_TOOL/)
  assert.doesNotMatch(source, /source=tools\/userexam-crypto\/dist/)
  const script = fs.readFileSync(path.join(root, 'scripts/build-userexam-exe-wine.sh'), 'utf8')
  const pins = fs.readFileSync(path.join(root, 'tools/userexam-crypto/requirements-build.txt'), 'utf8')
  assert.match(source, /^COPY --from=userexam-builder \/build\/tools\/userexam-crypto\/dist\/userexam-crypto\.exe /m)
  assert.match(script, /^PYTHON_INSTALLER_SHA256=[0-9a-f]{64}$/m)
  assert.match(script, /--require-hashes/)
  assert.match(script, /--selftest/)
  assert.match(pins, /^pyinstaller==6\.22\.3 /m)
  assert.match(pins, /--hash=sha256:[0-9a-f]{64}/)
})

test('both bundled ES archives have distinct SHA-512 pins and stay off the exposed port list', () => {
  assert.notEqual(checksums.amd64, checksums.arm64)
  for (const [arch, pin] of Object.entries(checksums)) {
    assert.match(pin, /^[0-9a-f]{128}$/)
    assert.ok(source.includes(arch + ') arch=' + (arch === 'amd64' ? 'x86_64' : 'aarch64') + '; sha=' + pin))
  }
  assert.doesNotMatch(source, /^EXPOSE .*\b(?:8061|9200|9300)\b/m)
})

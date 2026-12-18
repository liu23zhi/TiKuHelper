// Independent expectations for the two shell instructions executed by the
// failure harness. Only run a Dockerfile line after exact comparison here.
const checksums = {
  amd64: '2c1f137ba37355f653401dfb71a761f0a20c92ac65707035c118130bc7ca6892406705f9b9d48a53dc44be41a6fa437be05c6405f357622807043b82c2d97ce4',
  arm64: '6f574cbf19cd2f83590f72805f37f5b0f8344fef2970a087738e1da80f4c279476fce123cfa72f017239cb17e44c4c5127d587ba2deaad8ca9bbee339c5921f5',
}
const packageRun = [
  'RUN apt-get update',
  '&& DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ca-certificates tzdata nginx wget',
  '&& update-ca-certificates',
  '&& rm -rf /var/lib/apt/lists/*',
].join('  ')
const elasticRun = [
  'RUN set -eu; case "$TARGETARCH" in',
  'amd64) arch=x86_64; sha=' + checksums.amd64 + ' ;;',
  'arm64) arch=aarch64; sha=' + checksums.arm64 + ' ;;',
  '*) echo "unsupported architecture: $TARGETARCH" >&2; exit 1 ;; esac;',
  'wget -q -O /tmp/es.tgz "https://artifacts.elastic.co/downloads/elasticsearch/elasticsearch-8.19.26-linux-$arch.tar.gz";',
  'echo "$sha  /tmp/es.tgz" | sha512sum --check -;',
  'mkdir -p /opt/elasticsearch /var/lib/tiku-elasticsearch;',
  'tar -xzf /tmp/es.tgz --no-same-owner --strip-components=1 -C /opt/elasticsearch;',
  'rm /tmp/es.tgz; mkdir -p /opt/elasticsearch/logs;',
  'groupadd --gid 10001 elasticsearch;',
  'useradd --uid 10001 --gid 10001 --home-dir /opt/elasticsearch --no-create-home elasticsearch;',
  'chown -R 10001:10001 /opt/elasticsearch/config /opt/elasticsearch/logs /var/lib/tiku-elasticsearch',
].join('  ')
module.exports = { checksums, packageRun, elasticRun }

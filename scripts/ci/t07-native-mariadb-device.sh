#!/usr/bin/env bash
# Opt-in two-process MariaDB integration. Invoke from TiKuHelper's checkout
# root. Only a cached image on a local engine is used; no bridge or host mounts.
set -euo pipefail
umask 077
test -f go.mod && test -d internal/api || { echo 'Run this fixture from the TiKuHelper checkout root.' >&2; exit 2; }
command="${T07_DOCKER_EXECUTABLE:-docker}"
context="${T07_DOCKER_CONTEXT:-default}"
engine_cmd=(env -u DOCKER_HOST -u DOCKER_CONTEXT "$command")
engine=$("${engine_cmd[@]}" context inspect "$context" --format '{{.Endpoints.docker.Host}}' | tr -d '\r')
case "$engine" in
    unix:///var/run/docker.sock|npipe:////./pipe/dockerDesktopLinuxEngine) ;;
    *) echo 'Only the standard local Linux or Docker Desktop engine may run this fixture.' >&2; exit 2 ;;
esac
docker=("${engine_cmd[@]}" --context "$context")
image=$("${docker[@]}" image inspect mariadb:13.0.2 --format '{{.Id}} {{.Os}} {{.Architecture}}' | tr -d '\r')
[[ "$image" =~ ^sha256:[a-f0-9]{64}\ linux\ amd64$ ]] || { echo 'Cache the official MariaDB 13.0.2 linux/amd64 test image separately (no pulls in this fixture).' >&2; exit 2; }
work=$(mktemp -d "${TMPDIR:-/tmp}/t07-mariadb-device.XXXXXX")
echo "fixture local transcripts: $work"
go_command="${T07_GO_EXECUTABLE:-go}"
env -u SQL_DSN GOOS=linux GOARCH=amd64 CGO_ENABLED=0 GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off     "$go_command" test -c -o "$work/test-bin" ./internal/api

label="com.tiku.fixture.native-device-restart"
owner=$(basename "$work")
db=t07_native_mariadb_device_fixture
dir=/tmp/t07-native-mariadb-device
cid=
cleanup() {
    local rc=$?
    trap - EXIT
    if [[ "$cid" =~ ^[a-f0-9]{64}$ ]]; then
        local value
        value=$("${docker[@]}" inspect --format "{{index .Config.Labels \"$label\"}}" "$cid" | tr -d '\r') || value=
        if [[ "$value" == "$owner" ]] && "${docker[@]}" container stop --time 5 "$cid" >"$work/stop.stdout" &&
           "${docker[@]}" container rm --volumes "$cid" >"$work/remove.stdout"; then
            if ! "${docker[@]}" container inspect "$cid" >"$work/remove-check.stdout" 2>"$work/remove-check.stderr" &&
               grep -Eq 'No such (container|object)' "$work/remove-check.stderr"; then
                echo "T07_NATIVE_MARIADB_DEVICE removed own container $cid"
            else
                echo "Could not prove fixture container was removed: $cid" >&2; rc=1
            fi
        else
            echo "Could not confirm cleanup of owned fixture container $cid" >&2; rc=1
        fi
    fi
    exit "$rc"
}
trap cleanup EXIT
cid=$("${docker[@]}" run -d --pull=never --network none --tmpfs /var/lib/mysql --tmpfs /tmp:rw,exec,nosuid,nodev     --label "$label=$owner" -e MARIADB_ALLOW_EMPTY_ROOT_PASSWORD=1 -e MARIADB_DATABASE="$db"     "${image%% *}" --skip-networking | tr -d '\r')
[[ "$cid" =~ ^[a-f0-9]{64}$ ]]
spec=$("${docker[@]}" inspect --format '{{.HostConfig.NetworkMode}} {{json .HostConfig.PortBindings}} {{json .HostConfig.Binds}}' "$cid" | tr -d '\r')
[[ "$spec" =~ ^none\ (null|\{\})\ (null|\[\])$ ]] || { echo 'Fixture has network or host bindings.' >&2; exit 1; }
printf 'container isolation: %s\n' "$spec"
for ((i=0; i<40; i++)); do
    if "${docker[@]}" exec "$cid" sh -c       '[ "$(cat /proc/1/comm)" = mariadbd ] && mariadb --protocol=socket -Nse "SELECT DATABASE(), VERSION(), @@skip_networking" "$1"'       sh "$db" >"$work/ready.stdout" 2>"$work/ready.stderr"; then
        break
    fi
    sleep 1
done
grep -Eq "^$db[[:space:]]+[^[:space:]]*MariaDB[^[:space:]]*[[:space:]]+1[[:space:]]*$" "$work/ready.stdout" || { echo 'Owned socket-only MariaDB failed preflight.' >&2; exit 1; }
cat "$work/ready.stdout"
"${docker[@]}" exec "$cid" mkdir -m 700 "$dir"
"${docker[@]}" exec -i "$cid" sh -c 'umask 077; cat >"$1/test-bin" && chmod 700 "$1/test-bin"' sh "$dir" <"$work/test-bin"
sum=$(sha256sum "$work/test-bin" | cut -d' ' -f1)
copied=$("${docker[@]}" exec "$cid" sha256sum "$dir/test-bin" | cut -d' ' -f1)
[[ "$sum" == "$copied" ]]
for phase in write restart; do
    if "${docker[@]}" exec -w "$dir"         -e "T07_NATIVE_MARIADB_DEVICE_STAGE=$phase"         -e "SQL_DSN=root@unix(/run/mysqld/mysqld.sock)/$db?parseTime=true&loc=UTC"         -e JWT_SECRET=T07NativeDeviceMariaDBContract246Synthetic -e TIKU_ADMIN_PASSWORD=T07MariaDBFixture246!         -e TIKU_APP_MODE=production -e EXTENSION_UPDATE_ENABLED=false -e EXTENSION_EDGE_ID= -e EXTENSION_CHROME_ID=         "$cid" sh -c 'umask 077; exec ./test-bin -test.run "^TestOrdinaryHostMariaDBColdRestartFixture$" -test.v -test.timeout=45s'         >"$work/$phase.stdout" 2>"$work/$phase.stderr"; then
        if [[ "$phase" == write ]]; then marker=writer; else marker=restart; fi
        grep -F "T07_NATIVE_MARIADB_DEVICE $marker " "$work/$phase.stdout"
    else
        cat "$work/$phase.stdout" "$work/$phase.stderr" >&2
        exit 1
    fi
done

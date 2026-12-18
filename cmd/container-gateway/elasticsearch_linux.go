package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const esHome = "/opt/elasticsearch"
const esUID = 10001

// The file realm is local to this process group. Neither Docker environment
// inspection nor command line arguments contain an Elasticsearch credential.
func prepareES(home, data, runtime string, uid int) error {
	var bytes [32]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return err
	}
	secret := []byte(base64.RawURLEncoding.EncodeToString(bytes[:]))
	hash, err := bcrypt.GenerateFromPassword(secret, bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	// An isolated Docker network does not populate /etc/hosts with the
	// container hostname. Keep Java DNS local without changing host settings.
	hostname, err := os.Hostname()
	if err != nil {
		return err
	}
	for name, body := range map[string]string{
		"tiku.hosts": "127.0.0.1 localhost " + hostname + "\n::1 localhost\n",
		"elasticsearch.yml": fmt.Sprintf(`cluster.name: tiku
node.name: tiku
discovery.type: single-node
network.host: 127.0.0.1
http.port: 9200
transport.port: 9300
path.data: %s
xpack.security.enabled: true
xpack.security.autoconfiguration.enabled: false
xpack.ml.enabled: false
ingest.geoip.downloader.enabled: false
node.store.allow_mmap: false
`, data),
		"roles.yml":   "tiku_search:\n  cluster: [monitor]\n  indices:\n    - names: ['tiku-*']\n      privileges: [all]\n",
		"users":       "tiku:" + string(hash) + "\n",
		"users_roles": "tiku_search:tiku\n",
	} {
		if err := writePrivateFile(filepath.Join(home, "config", name), []byte(body), uid); err != nil {
			return err
		}
	}
	return writePrivateFile(filepath.Join(runtime, "elastic.password"), secret, os.Geteuid())
}

// The ES config directory is writable by a less privileged process. Never
// follow a symlink left behind by a previous container run.
func writePrivateFile(path string, value []byte, uid int) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tiku-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(value); err == nil {
		err = f.Chown(uid, uid)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func startEmbeddedES(ctx context.Context) func() {
	if err := prepareES(esHome, "/var/lib/tiku-elasticsearch", runtimeRoot, esUID); err != nil {
		log.Printf("Elasticsearch initialization failed, using database: %v", err)
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		delay := time.Second
		for ctx.Err() == nil {
			cmd := exec.Command(esHome + "/bin/elasticsearch")
			cmd.Dir = esHome
			hosts := "-Djdk.net.hosts.file=" + esHome + "/config/tiku.hosts"
			cmd.Env = []string{"HOME=" + esHome, "PATH=/usr/bin:/bin", "LANG=C.UTF-8", "TZ=Asia/Shanghai",
				"CLI_JAVA_OPTS=" + hosts, "ES_JAVA_OPTS=-Xms512m -Xmx512m -XX:ActiveProcessorCount=2 " + hosts}
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: esUID, Gid: esUID}, Setpgid: true}
			began := time.Now()
			err := cmd.Start()
			if err == nil {
				exited := make(chan error, 1)
				go func() { exited <- cmd.Wait() }()
				select {
				case err = <-exited:
				case <-ctx.Done():
					_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
					select {
					case <-exited:
					case <-time.After(8 * time.Second):
						_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
						<-exited
					}
					return
				}
			}
			if time.Since(began) > time.Minute {
				delay = time.Second
			}
			log.Printf("Elasticsearch unavailable (%v), retry in %s; using database", err, delay)
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			delay = min(60*time.Second, delay*2)
		}
	}()
	return func() { cancel(); <-done }
}

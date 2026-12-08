// A Linux-only synthetic visited-link benchmark. It never opens a browser profile.
package main

import (
	"bufio"
	"crypto/md5"
	"database/sql"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const prefix = "https://example.test/pages/"
const urlSize = len(prefix) + 8
const query = "SELECT 1 FROM visited WHERE url = ?"

func must[T any](value T, err error) T {
	check(err)
	return value
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func url(buffer []byte, id int) []byte {
	return strconv.AppendInt(append(buffer[:0], prefix...), int64(10000000+id), 10)
}

func fingerprint(url []byte) uint64 {
	sum := md5.Sum(url)
	value := binary.LittleEndian.Uint64(sum[:8])
	if value == 0 {
		return 1 // Zero marks an empty slot.
	}
	return value
}

// find returns either the matching slot or the first empty slot. The builder
// never fills more than half the slots, so a miss always terminates.
func find(table []byte, value uint64) (int, bool) {
	offset := int(value%uint64(len(table)/8)) * 8
	for {
		slot := binary.LittleEndian.Uint64(table[offset : offset+8])
		if slot == 0 || slot == value {
			return offset, slot == value
		}
		offset += 8
		if offset == len(table) {
			offset = 0
		}
	}
}

func prepare(dir string, count int) {
	index := must(os.OpenFile(filepath.Join(dir, "index"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600))
	check(index.Truncate(int64(count * 16)))
	table := must(syscall.Mmap(int(index.Fd()), 0, count*16, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED))
	db := must(sql.Open("sqlite3", filepath.Join(dir, "history.db")))
	_, err := db.Exec("CREATE TABLE visited (url TEXT PRIMARY KEY) WITHOUT ROWID")
	check(err)
	tx := must(db.Begin())
	insert := must(tx.Prepare("INSERT INTO visited VALUES (?)"))
	var buffer [urlSize]byte
	for i := 0; i < count; i++ {
		key := url(buffer[:], 2*i)
		value := fingerprint(key)
		offset, _ := find(table, value)
		binary.LittleEndian.PutUint64(table[offset:offset+8], value)
		_, err := insert.Exec(string(key))
		check(err)
	}
	check(insert.Close())
	check(tx.Commit())
	check(db.Close())
	check(syscall.Munmap(table))
	check(index.Close())
}

func openQuery(dir string) (*sql.DB, *sql.Stmt) {
	db := must(sql.Open("sqlite3", filepath.Join(dir, "history.db")+"?mode=ro&_cache_size=-2048"))
	db.SetMaxOpenConns(1)
	return db, must(db.Prepare(query))
}

func lookup(stmt *sql.Stmt, key []byte) byte {
	var found byte
	err := stmt.QueryRow(string(key)).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return 0
	}
	check(err)
	return found
}

type request struct {
	key   [urlSize]byte
	reply chan byte
}

// One goroutine owns the SQL lookup path. Connection goroutines enqueue work
// and can each have one request pending, independently of the other clients.
func serve(dir, mode, profile string) {
	if mode == "serve-sqlite" {
		db, stmt := openQuery(dir)
		defer db.Close()
		defer stmt.Close()
		requests := make(chan request, 64)
		go func() {
			for job := range requests {
				job.reply <- lookup(stmt, job.key[:])
			}
		}()
		serveConnections(dir, profile, requests)
		return
	}
	serveConnections(dir, profile, nil)
}

func serveConnections(dir, profile string, requests chan request) {
	listener := must(net.Listen("unix", filepath.Join(dir, "socket")))
	defer listener.Close()
	stopProfile := startProfile(profile)
	defer stopProfile()
	fmt.Println("ready")
	var clients sync.WaitGroup
	for {
		conn := must(listener.Accept())
		clients.Add(1)
		go func() {
			defer clients.Done()
			defer conn.Close()
			job := request{reply: make(chan byte, 1)}
			for {
				if _, err := io.ReadFull(conn, job.key[:]); err != nil {
					return
				}
				var result [1]byte
				if requests != nil {
					requests <- job
					result[0] = <-job.reply
				}
				if _, err := conn.Write(result[:]); err != nil {
					return
				}
			}
		}()
		// The profile run uses one connection and exits cleanly at EOF.
		if profile != "" {
			clients.Wait()
			return
		}
	}
}

func startProfile(path string) func() {
	if path == "" {
		return func() {}
	}
	file := must(os.Create(path))
	check(pprof.StartCPUProfile(file))
	return func() {
		pprof.StopCPUProfile()
		check(file.Close())
	}
}

func pss(pid int) int {
	file := must(os.Open(fmt.Sprintf("/proc/%d/smaps_rollup", pid)))
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 3 && fields[0] == "Pss:" {
			return must(strconv.Atoi(fields[1]))
		}
	}
	check(scanner.Err())
	log.Fatal("Pss missing from smaps_rollup")
	return 0
}

func benchmark(dir, mode string, count, workers, total, serverPID int, profile string) {
	open := func() (func([]byte) byte, func()) {
		conn := must(net.Dial("unix", filepath.Join(dir, "socket")))
		var reply [1]byte
		return func(key []byte) byte {
			_, err := conn.Write(key)
			check(err)
			_, err = io.ReadFull(conn, reply[:])
			check(err)
			return reply[0]
		}, func() { check(conn.Close()) }
	}
	switch mode {
	case "mmap":
		index := must(os.Open(filepath.Join(dir, "index")))
		if must(index.Stat()).Size() != int64(count*16) {
			log.Fatal("index size does not match -urls")
		}
		table := must(syscall.Mmap(int(index.Fd()), 0, count*16, syscall.PROT_READ, syscall.MAP_SHARED))
		check(index.Close())
		defer func() { check(syscall.Munmap(table)) }()
		open = func() (func([]byte) byte, func()) {
			return func(key []byte) byte {
				if _, hit := find(table, fingerprint(key)); hit {
					return 1
				}
				return 0
			}, func() {}
		}
	case "sqlite-local":
		db, stmt := openQuery(dir)
		defer db.Close()
		defer stmt.Close()
		open = func() (func([]byte) byte, func()) {
			return func(key []byte) byte { return lookup(stmt, key) }, func() {}
		}
	case "sqlite-ipc", "echo":
	default:
		log.Fatalf("unknown mode: %s", mode)
	}

	stopProfile := startProfile(profile)
	samples := make([]time.Duration, total)
	begin := make(chan struct{})
	release := make(chan struct{})
	var ready, finished, closed sync.WaitGroup
	ready.Add(workers)
	finished.Add(workers)
	closed.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func(worker int) {
			defer closed.Done()
			read, close := open()
			defer close()
			rng := rand.New(rand.NewSource(int64(worker + 42)))
			var buffer [urlSize]byte
			for i := 0; i < 20000; i++ {
				read(url(buffer[:], rng.Intn(2*count)))
			}
			ready.Done()
			<-begin
			for i := total * worker / workers; i < total*(worker+1)/workers; i++ {
				id := rng.Intn(2 * count)
				key := url(buffer[:], id)
				start := time.Now()
				hit := read(key)
				samples[i] = time.Since(start)
				if mode != "echo" && (hit == 1) != (id%2 == 0) {
					log.Fatalf("incorrect answer for %s", key)
				}
			}
			finished.Done()
			<-release
		}(worker)
	}
	ready.Wait()
	start := time.Now()
	close(begin)
	finished.Wait()
	elapsed := time.Since(start)
	clientPSS := pss(os.Getpid())
	var servicePSS int
	if serverPID > 0 {
		servicePSS = pss(serverPID)
	}
	close(release)
	closed.Wait()
	stopProfile()
	slices.Sort(samples)
	fmt.Printf("%d,%s,%d,%d,%d,%d,%.0f,%d,%d,%d,%d\n", count, mode, workers, total,
		samples[total/2].Nanoseconds(), samples[total*95/100].Nanoseconds(),
		float64(total)/elapsed.Seconds(), clientPSS, servicePSS,
		must(os.Stat(filepath.Join(dir, "index"))).Size(),
		must(os.Stat(filepath.Join(dir, "history.db"))).Size())
}

func main() {
	dir := flag.String("dir", ".", "fixture directory")
	mode := flag.String("mode", "mmap", "prepare, mmap, sqlite-local, sqlite-ipc, echo, serve-sqlite or serve-echo")
	count := flag.Int("urls", 10000, "number of visited URLs")
	workers := flag.Int("workers", 1, "number of concurrent clients")
	total := flag.Int("lookups", 100000, "total measured lookups")
	serverPID := flag.Int("server-pid", 0, "include this service's proportional set size")
	profile := flag.String("profile", "", "write a Go CPU profile to this path")
	flag.Parse()
	if *count < 1 || *count > 45000000 || *workers < 1 || *total < *workers || *serverPID < 0 {
		log.Fatal("invalid URL, worker, lookup or server PID count")
	}
	switch *mode {
	case "prepare":
		prepare(*dir, *count)
	case "serve-sqlite", "serve-echo":
		serve(*dir, *mode, *profile)
	default:
		benchmark(*dir, *mode, *count, *workers, *total, *serverPID, *profile)
	}
}

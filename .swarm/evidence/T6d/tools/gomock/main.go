// Standalone mock HolyArrs upstream for T6d churn. Prints its port, serves until SIGTERM, then prints counters.
package main

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
)

const key = "hak_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

var calls, nokey atomic.Int64

func main() {
	l, _ := net.Listen("tcp4", "127.0.0.1:0")
	fmt.Println(l.Addr().(*net.TCPAddr).Port)
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("X-Api-Key") != key {
			nokey.Add(1)
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/artwork") {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Content-Length", "300000")
			b := make([]byte, 10000)
			for i := 0; i < 30; i++ {
				if _, err := w.Write(b); err != nil {
					return
				}
			}
			return
		}
		items := []map[string]any{}
		for i := 0; i < rand.Intn(31); i++ {
			items = append(items, map[string]any{"kind": []string{"movie", "show"}[rand.Intn(2)], "tmdb_id": fmt.Sprint(1000 + i),
				"name": fmt.Sprintf("Title %d é中", i), "overview": strings.Repeat("x", 10+rand.Intn(900)), "year": 1990 + i%30,
				"poster": fmt.Sprintf("/img/t/w342/p%d.jpg", i), "backdrop": fmt.Sprintf("/img/t/w780/b%d.jpg", i)})
		}
		body, _ := json.Marshal(map[string]any{"items": items})
		if rand.Intn(20) == 0 {
			body = []byte("{not json")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	})
	go http.Serve(l, mux)
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGTERM)
	<-c
	fmt.Printf("calls=%d nokey=%d\n", calls.Load(), nokey.Load())
}

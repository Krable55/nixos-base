// Kernel-level probe: N workers make Connection-close HTTP calls to a loopback server; report latency tail.
package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
)

func main() {
	port := os.Args[1]
	var mu sync.Mutex
	var slow, total int
	var worst time.Duration
	tr := &http.Transport{DisableKeepAlives: true}
	cl := &http.Client{Transport: tr, Timeout: 20 * time.Second}
	var wg sync.WaitGroup
	for w := 0; w < 24; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 250; i++ {
				t0 := time.Now()
				r, err := cl.Get("http://127.0.0.1:" + port + "/api/v1/x")
				if err == nil {
					io.Copy(io.Discard, r.Body)
					r.Body.Close()
				}
				d := time.Since(t0)
				mu.Lock()
				total++
				if d > 900*time.Millisecond || err != nil {
					slow++
				}
				if d > worst {
					worst = d
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	fmt.Printf("total=%d slow(>0.9s or err)=%d worst=%v\n", total, slow, worst)
}

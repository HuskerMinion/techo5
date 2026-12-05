package main

import (
	"log/slog"
	"net/http"
	"os"
)

// filesAddr is on this machine only: the files are for dashcast's own browser.
const filesAddr = "127.0.0.1:9556"

// serveFiles serves a folder of web pages, so a page of one's own needs no web server beside dashcast.
// Nothing is cached, so a file replaced on disk is what the page gets when it asks again.
func serveFiles(dir string) {
	files := http.FileServer(http.Dir(dir))
	err := http.ListenAndServe(filesAddr, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		files.ServeHTTP(w, r)
	}))
	slog.Error("serving the files failed", "addr", filesAddr, "err", err)
	os.Exit(1)
}

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kylegrover/boredroom/core/app"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/store"
)

// cmdDoctor never opens an instance as an engine: that could migrate it.
func cmdDoctor(words []string, dataDir string) error {
	if len(words) > 1 {
		return errors.New("doctor [snapshot.db]")
	}
	snapshot := ""
	if len(words) == 1 {
		snapshot = words[0]
	} else {
		live := filepath.Join(dataDir, app.DBFile)
		if _, err := os.Stat(live); err != nil {
			return fmt.Errorf("no instance in %s; pass --data or a snapshot", dataDir)
		}
		dir, err := os.MkdirTemp("", "doctor-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		db, err := store.Open(live)
		if err != nil {
			return err
		}
		snapshot = filepath.Join(dir, "snapshot.db")
		err = store.WriteSnapshot(db, snapshot)
		db.Close()
		if err != nil {
			return err
		}
	}
	r, err := engine.Doctor(snapshot)
	if err != nil {
		return err
	}
	fmt.Printf("%d events, %d derived rows compared\n", r.Events, r.Rows)
	for _, n := range r.Notes {
		fmt.Println("note:", n)
	}
	for _, p := range r.Problems {
		fmt.Println("PROBLEM:", p)
	}
	if len(r.Problems) > 0 {
		return fmt.Errorf("%d problems", len(r.Problems))
	}
	fmt.Println("all history reads the same with this build")
	return nil
}

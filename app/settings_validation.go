package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
)

func validateConfigPatch(patch map[string]json.RawMessage) error {
	raw, err := json.Marshal(patch)
	var typed Config
	if err != nil || json.Unmarshal(raw, &typed) != nil {
		return errors.New("A setting has the wrong type. Nothing was changed; enter numbers in numeric fields and try again.")
	}
	if raw, ok := patch["moneyCap"]; ok && (bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || !validSpendingCap(typed.MoneyCap)) {
		return errors.New("Set a weekly spending cap greater than zero. Zero does not mean unlimited; nothing was changed.")
	}
	if _, ok := patch["diskGB"]; ok && (typed.DiskGB < 5 || typed.DiskGB > 1000000) {
		return errors.New("Set a work-folder disk limit between 5 and 1,000,000 GB. Nothing was changed.")
	}
	if _, ok := patch["workers"]; ok && (typed.Workers < 1 || typed.Workers > maxWorkers) {
		return errors.New("Choose between 1 and 16 workers. Nothing was changed.")
	}
	return nil
}

func validSpendingCap(cap float64) bool {
	return cap > 0 && !math.IsNaN(cap) && !math.IsInf(cap, 0)
}

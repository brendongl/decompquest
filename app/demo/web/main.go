//go:build js && wasm

// The one-minute demo's compiler and byte check, for the "Try it in your browser" page of the website.
// It is the same code the app runs. It reads and sends nothing.
package main

import (
	"encoding/json"
	"syscall/js"

	"github.com/sparecycles/sparecycles/app/demo"
)

func text(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return `{"fail":"The demo could not be read. Reload the page."}`
	}
	return string(b)
}

func main() {
	js.Global().Set("dqDemoLoad", js.FuncOf(func(js.Value, []js.Value) any { return text(demo.Load()) }))
	js.Global().Set("dqDemoCheck", js.FuncOf(func(_ js.Value, in []js.Value) any {
		if len(in) != 2 || in[0].Type() != js.TypeString || in[1].Type() != js.TypeString ||
			!demo.Known(in[0].String()) || len(in[1].String()) > 4*demo.MaxSource {
			return `{"fail":"The demo could not read that code. Put the original back and try a smaller change."}`
		}
		return text(demo.Check(in[0].String(), in[1].String()))
	}))
	select {} // the page keeps calling
}

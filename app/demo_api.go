package main

import "net/http"

type getRoute = func(string, func(http.ResponseWriter, *http.Request))
type postRoute = func(string, bool, func(http.ResponseWriter, *http.Request))

// registerDemoRoutes adds the endpoints for the one-minute demo.
func registerDemoRoutes(get getRoute, post postRoute) {}

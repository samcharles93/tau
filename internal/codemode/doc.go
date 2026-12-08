// Package codemode runs model-written JavaScript in a sandbox whose only
// capability is calling tools the host injects.
//
// A script is the body of an async function, so top-level await and return
// both work. Inside it, tools.name(args) returns a promise that resolves with
// the tool's result, and text(), console, store/load and the discovery
// globals mirror the surface pi's codemode uses, so the same script idioms
// work in both tools.
//
// The sandbox has no filesystem, network, timers, modules or process access.
// Everything a script can reach is a tool. It runs in this process, on one
// goroutine per execution, with a deadline, a call cap, a concurrency cap and
// output caps. There is no heap limit: goja offers none, so a script that
// allocates hard is bounded by the deadline alone.
package codemode

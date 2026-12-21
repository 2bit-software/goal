// Package godep is a plain-Go dependency: an imported Go struct carries no zero-value
// promise, so a goal literal of it is never judged.
package godep

type Handler interface{ Serve() }

type Server struct {
	Addr    string
	Handler Handler
}

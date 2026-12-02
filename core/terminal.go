package core

// NoTerminal keeps the commands sake runs to evaluate values (env and password
// values written as $(...), inventory scripts) off sake's terminal, so that one
// that would ask on it fails instead. The TUI sets it, as it owns the terminal.
// See DetachFromTerminal.
var NoTerminal bool

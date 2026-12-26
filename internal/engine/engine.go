package engine

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"cachex/internal/storage"
)

// Handler executes a validated command against store and returns a typed Result.
type Handler func(store storage.Store, args [][]byte) (Result, error)

// Command describes a registered command and its argument arity constraints.
// MaxArgs < 0 indicates an unbounded upper arity.
type Command struct {
	Name    string
	Summary string
	MinArgs int
	MaxArgs int
	Handler Handler
}

// Executor defines the wire-protocol-independent command execution interface.
type Executor interface {
	Execute(name string, args [][]byte) (Result, error)
}

// Registry maintains a thread-safe, case-insensitive mapping of command names
// to Command definitions.
type Registry struct {
	mu       sync.RWMutex
	commands map[string]Command
}

// NewRegistry creates an empty command Registry.
func NewRegistry() *Registry {
	return &Registry{
		commands: make(map[string]Command),
	}
}

// Register adds a command to the registry under its uppercased name.
func (r *Registry) Register(cmd Command) error {
	name := strings.ToUpper(strings.TrimSpace(cmd.Name))
	if name == "" {
		return fmt.Errorf("command name must not be empty")
	}
	if cmd.Handler == nil {
		return fmt.Errorf("command %q handler must not be nil", name)
	}
	if cmd.MinArgs < 0 {
		return fmt.Errorf("command %q min args must be non-negative", name)
	}
	if cmd.MaxArgs >= 0 && cmd.MaxArgs < cmd.MinArgs {
		return fmt.Errorf("command %q max args (%d) must be >= min args (%d)", name, cmd.MaxArgs, cmd.MinArgs)
	}

	cmd.Name = name

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.commands[name]; exists {
		return fmt.Errorf("command %q already registered", name)
	}
	r.commands[name] = cmd
	return nil
}

// Lookup finds a command by case-insensitive name.
func (r *Registry) Lookup(name string) (Command, bool) {
	key := strings.ToUpper(strings.TrimSpace(name))
	r.mu.RLock()
	cmd, ok := r.commands[key]
	r.mu.RUnlock()
	return cmd, ok
}

// Names returns all registered command names in sorted uppercase order.
func (r *Registry) Names() []string {
	r.mu.RLock()
	names := make([]string, 0, len(r.commands))
	for name := range r.commands {
		names = append(names, name)
	}
	r.mu.RUnlock()
	sort.Strings(names)
	return names
}

// Engine executes registered commands against a storage.Store.
type Engine struct {
	store    storage.Store
	registry *Registry
}

// NewEngine creates an Engine backed by store with all core Phase 02 commands
// registered. If store is nil, NewEngine panics because command execution
// requires a backing store.
func NewEngine(store storage.Store) *Engine {
	if store == nil {
		panic("engine.NewEngine: store must not be nil")
	}
	reg := NewRegistry()
	registerCoreCommands(reg)
	return &Engine{
		store:    store,
		registry: reg,
	}
}

// NewEngineWithRegistry creates an Engine using a caller-provided Registry.
// This supports custom command registration and isolated tests.
func NewEngineWithRegistry(store storage.Store, registry *Registry) *Engine {
	if store == nil {
		panic("engine.NewEngineWithRegistry: store must not be nil")
	}
	if registry == nil {
		panic("engine.NewEngineWithRegistry: registry must not be nil")
	}
	return &Engine{
		store:    store,
		registry: registry,
	}
}

// Registry returns the command registry used by this Engine.
func (e *Engine) Registry() *Registry {
	return e.registry
}

// Store returns the backing storage.Store.
func (e *Engine) Store() storage.Store {
	return e.store
}

// Execute dispatches name (case-insensitive) with args against the store.
func (e *Engine) Execute(name string, args [][]byte) (Result, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return Result{}, newCommandError(CodeEmptyCommand, "", "command name must not be empty", ErrEmptyCommand)
	}

	upper := strings.ToUpper(trimmed)
	cmd, ok := e.registry.Lookup(upper)
	if !ok {
		return Result{}, newCommandError(CodeUnknownCommand, upper, fmt.Sprintf("unknown command %q", name), ErrUnknownCommand)
	}

	if len(args) < cmd.MinArgs || (cmd.MaxArgs >= 0 && len(args) > cmd.MaxArgs) {
		return Result{}, newCommandError(
			CodeWrongArity,
			cmd.Name,
			fmt.Sprintf("wrong number of arguments for %q command", cmd.Name),
			ErrWrongArity,
		)
	}

	return cmd.Handler(e.store, args)
}

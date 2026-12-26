package engine

import "cachex/internal/storage"

// PersistenceController defines the minimal contract used by SAVE, BGSAVE, and
// LASTSAVE commands without coupling internal/engine to internal/persistence.
type PersistenceController interface {
	Save() error
	BGSave() error
	LastSave() int64
}

// RegisterPersistenceCommands registers SAVE, BGSAVE, and LASTSAVE on reg.
// If ctrl is nil, SAVE and BGSAVE return an error and LASTSAVE returns 0.
func RegisterPersistenceCommands(reg *Registry, ctrl PersistenceController) error {
	cmds := []Command{
		{
			Name:    "SAVE",
			Summary: "Synchronously saves a binary snapshot of the dataset to disk.",
			MinArgs: 0,
			MaxArgs: 0,
			Handler: func(storage.Store, [][]byte) (Result, error) {
				if ctrl == nil {
					return Result{}, newCommandError(CodeInvalidArgument, "SAVE", "persistence is not enabled", ErrInvalidArgument)
				}
				if err := ctrl.Save(); err != nil {
					return Result{}, newCommandError(CodeInvalidArgument, "SAVE", err.Error(), err)
				}
				return OKResult(), nil
			},
		},
		{
			Name:    "BGSAVE",
			Summary: "Asynchronously saves a binary snapshot of the dataset to disk.",
			MinArgs: 0,
			MaxArgs: 0,
			Handler: func(storage.Store, [][]byte) (Result, error) {
				if ctrl == nil {
					return Result{}, newCommandError(CodeInvalidArgument, "BGSAVE", "persistence is not enabled", ErrInvalidArgument)
				}
				if err := ctrl.BGSave(); err != nil {
					return Result{}, newCommandError(CodeInvalidArgument, "BGSAVE", err.Error(), err)
				}
				return SimpleString("Background saving started"), nil
			},
		},
		{
			Name:    "LASTSAVE",
			Summary: "Returns the Unix timestamp (seconds) of the last successful snapshot.",
			MinArgs: 0,
			MaxArgs: 0,
			Handler: func(storage.Store, [][]byte) (Result, error) {
				if ctrl == nil {
					return Integer(0), nil
				}
				return Integer(ctrl.LastSave()), nil
			},
		},
	}

	for _, cmd := range cmds {
		if err := reg.Register(cmd); err != nil {
			return err
		}
	}
	return nil
}

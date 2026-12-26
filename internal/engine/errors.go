package engine

import (
	"errors"
	"fmt"
)

// ErrorCode classifies structured command errors independently of wire framing.
type ErrorCode string

const (
	CodeEmptyCommand    ErrorCode = "ERR_EMPTY_COMMAND"
	CodeUnknownCommand  ErrorCode = "ERR_UNKNOWN_COMMAND"
	CodeWrongArity      ErrorCode = "ERR_WRONG_ARITY"
	CodeWrongType       ErrorCode = "ERR_WRONG_TYPE"
	CodeNotInteger      ErrorCode = "ERR_NOT_INTEGER"
	CodeIntegerOverflow ErrorCode = "ERR_INTEGER_OVERFLOW"
	CodeNotFloat        ErrorCode = "ERR_NOT_FLOAT"
	CodeNoSuchKey       ErrorCode = "ERR_NO_SUCH_KEY"
	CodeOutOfRange      ErrorCode = "ERR_OUT_OF_RANGE"
	CodeOOM             ErrorCode = "ERR_OOM"
	CodeInvalidArgument ErrorCode = "ERR_INVALID_ARGUMENT"
)

// Sentinel errors returned as the underlying Cause of CommandError values.
var (
	ErrEmptyCommand    = errors.New("empty command")
	ErrUnknownCommand  = errors.New("unknown command")
	ErrWrongArity      = errors.New("wrong number of arguments")
	ErrWrongType       = errors.New("wrong type operation")
	ErrNotInteger      = errors.New("value is not an integer or out of range")
	ErrIntegerOverflow = errors.New("increment or decrement would overflow")
	ErrNotFloat        = errors.New("value is not a valid float")
	ErrNoSuchKey       = errors.New("no such key")
	ErrOutOfRange      = errors.New("index out of range")
	ErrOOM             = errors.New("OOM command not allowed when used memory > 'maxmemory'")
	ErrInvalidArgument = errors.New("invalid argument")
)

// CommandError is a structured error produced by the command engine.
type CommandError struct {
	Code    ErrorCode
	Command string
	Message string
	Cause   error
}

// Error implements the error interface.
func (e *CommandError) Error() string {
	if e.Command != "" {
		return fmt.Sprintf("%s (%s): %s", e.Code, e.Command, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap returns the underlying sentinel error for errors.Is matching.
func (e *CommandError) Unwrap() error {
	return e.Cause
}

func newCommandError(code ErrorCode, command, message string, cause error) error {
	return &CommandError{
		Code:    code,
		Command: command,
		Message: message,
		Cause:   cause,
	}
}

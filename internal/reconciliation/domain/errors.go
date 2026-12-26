package domain

import "errors"

// ErrInvalidArgument is returned when a domain command is malformed.
var ErrInvalidArgument = errors.New("invalid argument")

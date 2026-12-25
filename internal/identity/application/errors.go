package application

import "errors"

var (
	ErrInvalidToken     = errors.New("invalid token")
	ErrInvalidAPIKey    = errors.New("invalid api key")
	ErrAPIKeyNotFound   = errors.New("api key not found")
	ErrForbidden        = errors.New("forbidden")
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrMerchantNotFound = errors.New("merchant not found")
)

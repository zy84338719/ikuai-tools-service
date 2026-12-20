package errors

import (
	pkgerrors "github.com/oekit/pkg/errors"
)

const (
	CodeSuccess            = 0
	CodeBadRequest         = 1001
	CodeUnauthorized       = 1002
	CodeForbidden          = 1003
	CodeNotFound           = 1004
	CodeConflict           = 1005
	CodeInternalError      = 1006
	CodeServiceUnavailable = 1007
	CodeTooManyRequests    = 1008
)

var codeMessages = map[int]string{
	CodeSuccess:            "success",
	CodeBadRequest:         "bad request",
	CodeUnauthorized:       "unauthorized",
	CodeForbidden:          "forbidden",
	CodeNotFound:           "not found",
	CodeConflict:           "conflict",
	CodeInternalError:      "internal server error",
	CodeServiceUnavailable: "service unavailable",
	CodeTooManyRequests:    "too many requests",
}

// AppError aliases oekit/pkg/errors.BizError so the entire process shares a single
// authoritative BizError carrier compatible with oekit/middleware.Fail and errors.AsBizError.
type AppError = pkgerrors.BizError

func New(code int, message string) *AppError {
	return pkgerrors.NewBizError(code, message)
}

func Wrap(code int, message string, cause error) *AppError {
	return pkgerrors.WrapBizError(code, message, cause)
}

func GetMessage(code int) string {
	if msg, ok := codeMessages[code]; ok {
		return msg
	}
	return "unknown error"
}

func BadRequest(message string) *AppError {
	if message == "" {
		message = GetMessage(CodeBadRequest)
	}
	return pkgerrors.NewBizErrorWithStatus(CodeBadRequest, 400, message)
}

func Unauthorized(message string) *AppError {
	if message == "" {
		message = GetMessage(CodeUnauthorized)
	}
	return pkgerrors.NewBizErrorWithStatus(CodeUnauthorized, 401, message)
}

func Forbidden(message string) *AppError {
	if message == "" {
		message = GetMessage(CodeForbidden)
	}
	return pkgerrors.NewBizErrorWithStatus(CodeForbidden, 403, message)
}

func NotFound(message string) *AppError {
	if message == "" {
		message = GetMessage(CodeNotFound)
	}
	return pkgerrors.NewBizErrorWithStatus(CodeNotFound, 404, message)
}

func Conflict(message string) *AppError {
	if message == "" {
		message = GetMessage(CodeConflict)
	}
	return pkgerrors.NewBizErrorWithStatus(CodeConflict, 409, message)
}

func InternalError(message string) *AppError {
	if message == "" {
		message = GetMessage(CodeInternalError)
	}
	return pkgerrors.NewBizErrorWithStatus(CodeInternalError, 500, message)
}

func ServiceUnavailable(message string) *AppError {
	if message == "" {
		message = GetMessage(CodeServiceUnavailable)
	}
	return pkgerrors.NewBizErrorWithStatus(CodeServiceUnavailable, 503, message)
}

func TooManyRequests(message string) *AppError {
	if message == "" {
		message = GetMessage(CodeTooManyRequests)
	}
	return pkgerrors.NewBizErrorWithStatus(CodeTooManyRequests, 429, message)
}

func IsAppError(err error) bool {
	_, ok := pkgerrors.AsBizError(err)
	return ok
}

func GetErrorCode(err error) int {
	if biz, ok := pkgerrors.AsBizError(err); ok {
		return biz.BizCode
	}
	return CodeInternalError
}

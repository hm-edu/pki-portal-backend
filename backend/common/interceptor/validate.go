package interceptor

import (
	"context"
	"errors"
	"strings"

	"buf.build/go/protovalidate"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"
)

// ValidateServer returns an interceptor for servers that checks every
// request against the rules annotated in its proto definition (see
// https://protovalidate.com). Requests violating a rule are refused with the
// code "invalid_argument"; the violations are attached to the error as a
// buf.validate.Violations detail, so clients are able to assign them to the
// fields of a form.
func ValidateServer() (connect.ServerInterceptor, error) {
	validator, err := protovalidate.New()
	if err != nil {
		return nil, err
	}
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			return next(ctx, spec, &validatingStream{ServerStream: stream, validator: validator})
		}
	}, nil
}

type validatingStream struct {
	connect.ServerStream
	validator protovalidate.Validator
}

func (s *validatingStream) Receive(msg any) error {
	if err := s.ServerStream.Receive(msg); err != nil {
		return err
	}
	message, ok := msg.(proto.Message)
	if !ok {
		return nil
	}
	return validationError(s.validator.Validate(message))
}

// validationError converts the result of a validation into the error
// returned to the caller.
func validationError(err error) error {
	if err == nil {
		return nil
	}
	var violations *protovalidate.ValidationError
	if !errors.As(err, &violations) {
		// The rules themselves are broken, which is not up to the caller.
		return connect.NewError(connect.CodeInternal, "validating request failed").WithCause(err)
	}
	messages := make([]string, 0, len(violations.Violations))
	for _, violation := range violations.Violations {
		message := violation.Proto.GetMessage()
		if field := protovalidate.FieldPathString(violation.Proto.GetField()); field != "" {
			message = field + ": " + message
		}
		messages = append(messages, message)
	}
	result := connect.NewError(connect.CodeInvalidArgument, "Invalid request: "+strings.Join(messages, "; ")).WithCause(err)
	if detail, err := connectproto.NewErrorDetail(violations.ToProto()); err == nil {
		result = result.WithDetail(detail)
	}
	return result
}

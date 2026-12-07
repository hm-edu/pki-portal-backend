// Package portalapisconnect contains the generated Connect handlers and
// clients for the services defined in github.com/hm-edu/portal-apis.
//
// Run "go generate ./..." to regenerate the code after the portal-apis
// dependency has been updated.
package portalapisconnect

//go:generate sh -c "go run github.com/bufbuild/buf/cmd/buf@v1.76.0 generate --template buf.gen.yaml $(go list -m -f '{{.Dir}}' github.com/hm-edu/portal-apis)"

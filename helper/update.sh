#!/bin/bash
# Updates the Go dependencies of every backend module.
#
# A module whose update does not compile any more is rolled back and reported,
# so that the resulting pull request only ever contains working updates.
set -uo pipefail

# Our fork of smallstep/certificates is wired in via `replace`. `go get -u`
# never touches the right-hand side of a replace, so it is moved to the head of
# the fork explicitly. Always pin a commit (pseudo-version), never a tag: the
# fork's go.mod is what tells Go which go.step.sm/crypto & co. it needs.
FORK_MODULE=github.com/smallstep/certificates
FORK_REPO=github.com/hm-edu/certificates
FORK_BRANCH=${FORK_BRANCH:-master}

update() {
    local old
    old=$(grep "portal-common v0.0.0" go.mod || true)
    if grep -q "^replace $FORK_MODULE => $FORK_REPO " go.mod; then
        go mod edit -replace "$FORK_MODULE=$FORK_REPO@$FORK_BRANCH" || return 1
    fi
    go get -u ./... || return 1
    if [ -n "$old" ]; then
        sed -i 's@^.*portal-common v0.0.0.*$@'"$old"'@' go.mod
    fi
    go mod tidy || return 1
    # vet also compiles the tests
    go build ./... && go vet ./...
}

failed=()
for x in backend/*/ ; do
    [ -f "$x/go.mod" ] || continue
    pushd "$x" > /dev/null || exit 1
    echo "==> $x"
    if ! update; then
        echo "::error::dependency update of $x does not build, keeping the old versions"
        git checkout -- go.mod go.sum
        failed+=("$x")
    fi
    popd > /dev/null || exit 1
done

if [ ${#failed[@]} -gt 0 ]; then
    echo "Update failed for: ${failed[*]}"
    exit 1
fi

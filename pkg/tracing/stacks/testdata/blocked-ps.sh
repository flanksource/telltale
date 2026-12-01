#!/bin/sh
set -eu
: > "$TELLTALE_TEST_PS_STARTED"
kill -STOP "$$"

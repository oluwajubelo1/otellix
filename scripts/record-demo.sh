#!/usr/bin/env bash
# Records the budget demo (examples/budget-guardrail) as assets/demo.gif and
# assets/demo.mp4, using scripts/demo.tape.
#
#   ANTHROPIC_API_KEY=your_key scripts/record-demo.sh
#
# It makes real Anthropic calls, about $0.02 per recording. VHS runs in
# Docker (scripts/demo.Dockerfile), so Docker is all you need installed.
set -euo pipefail

cd "$(dirname "$0")/.."

if [ -z "${ANTHROPIC_API_KEY:-}" ]; then
	echo "Set ANTHROPIC_API_KEY first. A published recording should show real calls, not the mock provider." >&2
	exit 1
fi

if ! docker info >/dev/null 2>&1; then
	echo "Docker isn't running. Start it and try again." >&2
	exit 1
fi

# The Dockerfile copies nothing from the repo, so build without a context.
docker build -q -t otellix-demo-recorder - <scripts/demo.Dockerfile >/dev/null

# -e ANTHROPIC_API_KEY passes the key on without putting it on the command
# line. Running as your user keeps the recordings owned by you. The example
# is compiled first, so the recording doesn't sit waiting for the compiler.
docker run --rm \
	--user "$(id -u):$(id -g)" \
	-e HOME=/tmp \
	-e GOFLAGS=-buildvcs=false \
	-e ANTHROPIC_API_KEY \
	-v "$PWD":/vhs \
	--entrypoint bash \
	otellix-demo-recorder \
	-c 'go build -o /dev/null ./examples/budget-guardrail && vhs scripts/demo.tape'

echo "Saved assets/demo.gif and assets/demo.mp4"

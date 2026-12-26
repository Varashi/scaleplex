#!/usr/bin/env bash
# Run on the host against a locally built worker image:
#   bash worker/test-restricted-startup.sh IMAGE [extra docker create options]
# This covers startup and a software encode without PERFMON. It does not
# check the file capability or the i915 PMU counters.
set -euo pipefail

image=${1:?worker image required}
shift
container=$(docker create --network none --user 1000:100 --cap-drop ALL \
    --security-opt no-new-privileges --env WORKER_BACKEND=sw "$@" "$image")
trap 'docker rm -f "$container" >/dev/null' EXIT
docker start "$container" >/dev/null

# Check the real image entrypoint. Use the image's Bash to make requests
# over loopback without publishing a worker port or requiring curl.
if ! docker exec -i "$container" /usr/bin/timeout 30 /bin/bash -s <<'WORKER'
set -euo pipefail

for ((attempt = 0; attempt < 30; attempt++)); do
    if { exec 3<>/dev/tcp/127.0.0.1/3501; } 2>/dev/null; then
        printf 'GET /readyz HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n' >&3
        response=$(cat <&3)
        exec 3>&-
        if [[ $response == 'HTTP/1.1 200 '* ]]; then
            break
        fi
    fi
    sleep 0.5
done
if ((attempt == 30)); then
    echo 'Worker did not become ready' >&2
    exit 1
fi

job='{"session_id":"no-perfmon","args":["-nostdin","-v","error","-f","lavfi","-i","testsrc2=size=64x64:rate=10","-t","1","-c:v","libx264","-threads","1","/tmp/no-perfmon.mp4"]}'
exec 3<>/dev/tcp/127.0.0.1/3501
printf 'POST /task HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s' "${#job}" "$job" >&3
response=$(cat <&3)
exec 3>&-
if [[ $response != 'HTTP/1.1 200 '* || $response != *'ffmpeg exit: success'* ]]; then
    printf 'Worker job failed\n%s\n' "$response" >&2
    exit 1
fi
frames=$(ffprobe -v error -select_streams v:0 -count_frames -show_entries stream=nb_read_frames -of csv=p=0 /tmp/no-perfmon.mp4)
if [[ $frames != 10 ]]; then
    printf 'Expected 10 video frames, got %s\n' "$frames" >&2
    exit 1
fi
WORKER
then
    docker logs "$container" >&2
    exit 1
fi

docker stop "$container" >/dev/null
exit_code=$(docker inspect --format '{{.State.ExitCode}}' "$container")
if [[ $exit_code != 0 ]]; then
    docker logs "$container" >&2
    printf 'Expected a clean shutdown, got exit %s\n' "$exit_code" >&2
    exit 1
fi
echo 'Restricted worker started, encoded 10 frames and shut down cleanly'

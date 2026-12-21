# Daily worker availability

The default policy remains `manual`. To opt in to a daily working window:

```sh
worker --url "$origin" --ca "$ca_file" --token "$worker_file" \
  --state "$worker_state" --cpu 1 --concurrency 1 --memory 64 \
  --policy schedule --schedule 09:00-17:00 --schedule-zone Asia/Kolkata
```

The window includes its start and excludes its end. `22:00-06:00` crosses
midnight; equal start/end times are rejected. UTC is the default timezone.
IANA timezone data is embedded. During daylight-saving transitions, repeated
wall-clock minutes both follow the window and skipped minutes never occur.
Invalid configuration stops startup before credentials, state or networking.

Outside the window, the local gate cancels active rendering and subsequent
heartbeats release attempts. The coordinator can reassign work under the same
lease rules used by manual pause and worker loss. The local watcher checks the
clock every 75ms while the process is running; OS suspension can delay it, so
lease expiry remains the fallback. Clock corrections also change availability.

`compute worker pause STATE` always overrides the schedule and persists across
restarts. Resume removes only that manual pause: it does not open a closed
schedule window. `compute worker status` reports the manual pause marker only.
Stopping the process remains available offline. This policy adds no background
startup, CPU-percentage limit, battery sensor or thermal policy. Supply the
schedule flags on each standalone launch; the NixOS service interface is unchanged.

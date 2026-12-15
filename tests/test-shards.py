"""Balance the current -test.list, never decide which tests to run from cache."""
import sys
from pathlib import Path


def history(cache):
    try:
        if cache.parent.is_symlink() or cache.is_symlink() or not cache.is_file():
            return {}
        if cache.stat().st_size > 1 << 20:
            return {}
        hints = {}
        for line in cache.read_text().splitlines():
            name, duration = line.split()
            value = float(duration)
            if 0 <= value <= 600:
                hints[name] = max(value, 0.005)
        return hints
    except (OSError, ValueError):
        return {}  # Missing or malformed hints must not block testing.


def schedule(names, slots, cache):
    # Seed the cold run with the outliers. Other tests initially share a
    # package average; even a rounded 0.00s costs something to run.
    seconds = {
        'TestCodexFirstSendModelCheck': 9,
        'TestCodexFirstSendModelTimeout': 10,
        'TestMultiBackendRichJourneyTrace': 4.5,
        'TestRoutedPiStartedAckOrdering': 3.8,
        'TestHandledReceiptRetries': 3.8,
        'TestDashboardLayoutNeverOverflows': 20 if 'race' in cache.name else 2,
        'TestSessionForcedCloseReportsFailureWithoutBlockingReopen': 2,
        'TestCloseReclaimsDescendants': 2,
        'TestClientExitDiagnostic': 2,
        'TestStartedWriteCancellationInvalidatesTransport': 1,
        'TestSlowPreACKDialog': 1.4,
        'TestPreACKDialogRespectsCallerDeadline': 0.8,
    }
    seconds.update(history(cache))

    default = 0.35 if cache.name.startswith('daemon-') else 0.05
    costs = {name: seconds.get(name, default) for name in names}
    loads = [0.0] * min(slots, len(names))
    assigned = {}
    for name in sorted(names, key=costs.get, reverse=True):
        i = loads.index(min(loads))
        assigned[name] = i
        loads[i] += costs[name]
    # Keep discovery order within each shard.
    shards = [[] for _ in loads]
    for name in names:
        shards[assigned[name]].append(name)
    return shards


if __name__ == '__main__':
    names = [line.strip() for line in sys.stdin if line.startswith(('Test', 'Fuzz', 'Example'))]
    if not names:
        sys.exit('No tests discovered')
    print(len(names))
    for shard in schedule(names, int(sys.argv[1]), Path(sys.argv[2])):
        print('|'.join(shard))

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


def schedule_with_loads(names, slots, cache):
    # Seed the cold run with measured post-parallelization outliers. Other tests
    # initially share a package average; even a rounded 0.00s costs something.
    race = 'race' in cache.name
    seconds = {
        'TestPiDisplayedForkWire': 3.3 if race else 1.0,
        'TestCodexMCPAskQuestion': 3.0 if race else 0.9,
        'TestSearchListPageOneAtomicUnderConcurrentWrites': 2.8 if race else 0.7,
        'TestCodexBurstBeforeReceipt': 2.6 if race else 0.6,
        'TestSlowIndexWriteKeepsOtherSessionsResponsive': 2.5 if race else 0.8,
        'TestPluginTodoActionsOverWire': 2.5 if race else 0.7,
        'TestCodexSessionNames': 2.5 if race else 0.8,
        'TestCodexBurst': 2.4 if race else 0.5,
        'TestPiRetryQueue': 2.4 if race else 0.7,
        'TestPiResumeProofCompactRejectsAmbiguousState': 2.3 if race else 0.8,
        'TestBlockedActorKeepsOtherSessionsResponsive': 2.3 if race else 0.7,
        'TestPiOrphanPausedDraft': 2.2 if race else 0.8,
        'TestPluginSessionReadsDuringCatalogWrite': 2.1 if race else 0.6,
        'TestMultiBackendQueueStopEdges': 2.1 if race else 0.7,
        'TestMultiBackendIsolatedModelListWire': 1.8 if race else 0.6,
        'TestUndeclaredActions': 1.8 if race else 0.6,
        'TestRoutedPiStartedAckOrdering': 1.7 if race else 0.6,
        'TestNotifyPiTerminalEvidence': 1.7 if race else 0.6,
        'TestPiCompactColdRejectedAndLiveExclusivity': 1.7 if race else 0.6,
        'TestBackendContractTurnOutcomesAndQueueProtection': 1.6 if race else 0.5,
        'TestStaleNativeActions': 1.6 if race else 0.5,
        'TestColdHandoffTargetSubmit': 1.5 if race else 0.5,
        'TestQueueDispatchWriteFailure': 1.5 if race else 0.5,
        'TestColdHandoffBoundedConcurrencyAndCancellation': 1.5 if race else 0.5,
        'TestPluginOpenContextLimits': 1.5 if race else 0.4,
        'TestPiPendingDialogLifetime': 1.4 if race else 0.5,
        'TestPluginSessionContextSize': 1.4 if race else 0.4,
        'TestAdvertisedOwnerActions': 1.4 if race else 0.5,
        'TestNativeDeleteByOwningPiRoot': 1.4 if race else 0.5,
        'TestNotifyHandoffMetadataDecoupledFromMarkdown': 1.3 if race else 0.4,
        'TestNativeQuotaOverWire': 1.3 if race else 0.4,
        'TestPiDormantOwnerShortened': 1.3 if race else 0.4,
        'TestMultiBackendDelayedPiDoubleDraft': 1.3 if race else 0.4,
        'TestMultiBackendPartialPiHeader': 1.2 if race else 0.4,
        'TestCodexNativeQuestionnaire': 1.2 if race else 0.4,
        'TestPiCertifiedOwnerActionsWire': 1.2 if race else 0.4,
        'TestMultiBackendQueueRoundTripFIFO': 1.2 if race else 0.4,
        'TestPiVisibilityAfterDisconnect': 1.2 if race else 0.4,
        'TestPeerBacklogDropsOnlyStalledSubscriber': 1.2 if race else 0.4,
        'TestCodexLiveSteerAfterLongOutput': 1.2 if race else 0.4,
    }
    seconds.update(history(cache))

    default = 0.35 if 'daemon-' in cache.name else 0.05
    costs = {name: seconds.get(name, default) for name in names}
    count = max(1, min(slots, len(names)))
    loads = [0.0] * count
    assigned = {}
    for name in sorted(names, key=costs.get, reverse=True):
        i = loads.index(min(loads))
        assigned[name] = i
        loads[i] += costs[name]
    # Keep discovery order within each shard, and return shards longest-first (LPT).
    shards = [[] for _ in loads]
    for name in names:
        shards[assigned[name]].append(name)
    order = sorted(range(len(shards)), key=lambda idx: loads[idx], reverse=True)
    return [shards[i] for i in order], [loads[i] for i in order]


def schedule(names, slots, cache):
    shards, _ = schedule_with_loads(names, slots, cache)
    return shards


if __name__ == '__main__':
    args = sys.argv[1:]
    with_loads = False
    if args and args[0] == '--with-loads':
        with_loads = True
        args = args[1:]
    names = [line.strip() for line in sys.stdin if line.startswith(('Test', 'Fuzz', 'Example'))]
    if not names:
        sys.exit('No tests discovered')
    print(len(names))
    shards, loads = schedule_with_loads(names, int(args[0]), Path(args[1]))
    for shard, load in zip(shards, loads):
        if with_loads:
            print(f'{load:.3f}\t{"|".join(shard)}')
        else:
            print('|'.join(shard))

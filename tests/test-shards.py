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
        'TestMultiBackendQueueStopEdges': 5.0 if race else 1.5,
        'TestPiDisplayedForkWire': 4.5 if race else 1.3,
        'TestSearchListPageOneAtomicUnderConcurrentWrites': 4.5 if race else 0.8,
        'TestCodexMCPAskQuestion': 3.6 if race else 1.0,
        'TestCodexSessionNames': 3.4 if race else 1.1,
        'TestPluginSessionContextSize': 3.3 if race else 0.5,
        'TestCodexBurst': 3.2 if race else 0.5,
        'TestPiCloseCompletionOrderR5': 3.2 if race else 1.0,
        'TestPluginOpenContextLimits': 3.1 if race else 0.5,
        'TestProjectsRejectAmbiguousAndUnreadableEdits': 3.0 if race else 0.8,
        'TestStaleNativeActions': 3.0 if race else 0.9,
        'TestQueueDispatchWriteFailure': 2.9 if race else 0.9,
        'TestUndeclaredActions': 2.8 if race else 0.8,
        'TestToolViewWorkerSnapshotLimits': 2.6 if race else 0.6,
        'TestCodexLiveSteerAfterLongOutput': 2.6 if race else 0.8,
        'TestPiRetryQueue': 2.5 if race else 0.8,
        'TestCodexNativeQuestionnaire': 2.5 if race else 0.7,
        'TestPiPendingDialogLifetime': 2.5 if race else 0.8,
        'TestCodexBurstBeforeReceipt': 2.4 if race else 0.6,
        'TestPiResumeProofCompactRejectsAmbiguousState': 2.4 if race else 0.9,
        'TestDeleteHandoffConfirmationBoundToOwner': 2.3 if race else 0.7,
        'TestForkLiveAndCold': 2.3 if race else 0.8,
        'TestAdvertisedOwnerActions': 2.2 if race else 0.7,
        'TestBlockedActorKeepsOtherSessionsResponsive': 2.2 if race else 0.7,
        'TestNextStartsAfterSettlement': 2.2 if race else 0.7,
        'TestPiCertifiedOwnerActionsWire': 2.2 if race else 0.7,
        'TestIndexReadOffTheActor': 2.1 if race else 0.6,
        'TestNotifyHandoffMetadataDecoupledFromMarkdown': 2.1 if race else 0.6,
        'TestPluginTodoActionsOverWire': 2.1 if race else 0.6,
        'TestPeerBacklogDropsOnlyStalledSubscriber': 2.0 if race else 0.7,
        'TestPiCompactColdRejectedAndLiveExclusivity': 2.0 if race else 0.7,
        'TestPiOversizedFrameWire': 2.0 if race else 0.5,
        'TestUnifiedQueueAbortBeforeWritePreservesHeadAcrossErrors': 2.0 if race else 0.6,
        'TestBackendContractTurnOutcomesAndQueueProtection': 2.0 if race else 0.6,
        'TestRoutedPiStartedAckOrdering': 1.9 if race else 0.6,
        'TestCompactAdmissionMatrix': 1.9 if race else 0.6,
        'TestSlowIndexWriteKeepsOtherSessionsResponsive': 1.9 if race else 0.8,
        'TestPluginSessionReadsDuringCatalogWrite': 1.9 if race else 0.6,
        'TestNotifyCodexTerminal': 1.8 if race else 0.6,
        'TestCodexForkLive': 1.8 if race else 0.6,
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

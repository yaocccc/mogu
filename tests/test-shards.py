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
    # Seed the cold run with measured outliers. Other tests initially share a
    # package average; even a rounded 0.00s costs something to run.
    race = 'race' in cache.name
    seconds = {
        'TestSearchListPageOneAtomicUnderConcurrentWrites': 24.0 if race else 1.3,
        'TestPiControllerScenarios': 13.5 if race else 8.6,
        'TestTurnProjectorActivePressure': 9.5 if race else 0.9,
        'TestPiLiveWindowBytes': 7.2 if race else 0.4,
        'TestAgyWireDeferredHistoricalImagesNoStarvation': 7.0 if race else 0.4,
        'TestPiVisibleOwnerMutation': 6.2 if race else 2.2,
        'TestCodexFirstSendModelCheck': 6.2 if race else 5.1,
        'TestPiLiveWindowOversizedEnd': 5.9 if race else 0.25,
        'TestClientQueueCompactionAndByteBudget': 5.7 if race else 0.3,
        'TestMultiBackendRichJourneyTrace': 5.6 if race else 3.5,
        'TestControllerPiAbortMissingAck': 5.6 if race else 5.3,
        'TestPiForkOwnerEdges': 5.1 if race else 3.4,
        'TestStreamAfterLongTurn': 4.8 if race else 0.15,
        'TestPiResumeProofCompactRejectsAmbiguousState': 4.8 if race else 2.6,
        'TestR5PiTailNeedsConsumedUser': 4.5 if race else 1.2,
        'TestReconcileRoutedPi': 4.4 if race else 3.9,
        'TestHandoffActiveMemberReconcilesOnRestart': 4.3 if race else 1.6,
        'TestPeerBacklogDropsOnlyStalledSubscriber': 4.2 if race else 3.5,
        'TestReconcileCodexRestart': 3.8 if race else 1.4,
        'TestSecondaryPiReconcilesOnIdleEvidence': 3.7 if race else 2.8,
        'TestCodexBurst': 3.6 if race else 0.5,
        'TestHandledReceiptRetries': 3.6,
        'TestToolViewLiveWorkerOnFirstSubmit': 3.5 if race else 3.3,
        'TestPiHiddenMutation': 3.5 if race else 2.5,
        'TestWorkerSnapshotAuthority': 3.5 if race else 1.3,
        'TestRouteLiveToolUsage': 3.2 if race else 1.8,
        'TestMultiBackendSubmittedAfterCompleted': 3.1 if race else 1.7,
        'TestPiDisplayedForkWire': 3.0 if race else 1.4,
        'TestColdPiNativeMutationWire': 2.9 if race else 0.6,
        'TestCodexReleaseRequiresNativeBackgroundIdle': 2.8 if race else 0.8,
        'TestSlowIndexWriteKeepsOtherSessionsResponsive': 2.2 if race else 2.1,
        'TestTextOnlyPromptTooLargeAndClearedImageSlots': 2.4 if race else 0.5,
        'TestTranscriptPatchInvalidation': 2.2 if race else 0.4,
        'TestDaemonFollowIndependentReconnect': 2.0,
        'TestDashboardLayoutNeverOverflows': 1.5 if race else 0.3,
        'TestSessionForcedCloseReportsFailureWithoutBlockingReopen': 2.0,
        'TestCloseReclaimsDescendants': 2.0,
        'TestSlowPreACKDialog': 1.5,
        'TestPreACKDialogRespectsCallerDeadline': 1.4,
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

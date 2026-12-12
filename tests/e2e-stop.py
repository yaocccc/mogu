"""Stop only the pinned mogud from this test's private executable and cwd."""
import os
import select
import signal
import sys


def main():
    if sys.argv[1:] == ['--check']:
        # Signal zero checks support/permission without delivering a signal.
        fd = os.pidfd_open(os.getpid())
        signal.pidfd_send_signal(fd, 0)
        os.stat('/proc/self/exe')
        os.stat('/proc/self/cwd')
        return
    pid, root, parent = sys.argv[1:]
    pid = int(pid)
    if pid <= 1:
        sys.exit('invalid sandbox pid')
    try:
        fd = os.pidfd_open(pid)
    except ProcessLookupError:
        return
    poll = select.poll()
    poll.register(fd, select.POLLIN)
    if poll.poll(0):
        return
    proc = f'/proc/{pid}'
    try:
        if not (os.path.samefile(proc + '/exe', root + '/mogud') and
                os.path.samefile(proc + '/cwd', root + '/proj')):
            sys.exit('not the sandbox daemon')
        with open(proc + '/status') as status:
            if parent != '-' and f'PPid:\t{parent}\n' not in status:
                sys.exit('not the sandbox child')
        signal.pidfd_send_signal(fd, signal.SIGTERM)
    except (FileNotFoundError, ProcessLookupError):
        if not poll.poll(100):
            raise
    if not poll.poll(15000):
        sys.exit('sandbox daemon failed to exit')


if __name__ == '__main__':
    main()

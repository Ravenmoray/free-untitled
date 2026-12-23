# doas in Untitled

This is doas, the OpenBSD tool for running a command as another user,
as ported by Jesse Smith: https://github.com/slicer69/doas, release
6.3p12 (BSD 2-clause and ISC licences; see LICENSE and each file).
Administrators run commands as root with it; root itself is locked once
the computer is set up.

Only the files Untitled builds are here: doas.c, doas.h, env.c, parse.y
and the two manual pages.  The compat folder isn't needed: FreeBSD's C
library has every function in it.  usr.bin/doas builds it, with PAM
(service "doas", /etc/pam.d/doas) and login classes, and installs
/etc/doas.conf.

## Local changes

- doas.c, around authentication: upstream closes standard input and
  points standard output at standard error while PAM asks for the
  password, but on systems other than Linux restored only standard input,
  so a command's output went to standard error: `doas ls > list` wrote
  the list to the terminal.  Both are now saved before either changes
  and both restored, after PAM's messages are flushed; standard input is
  pointed at /dev/null rather than left closed, so nothing PAM opens can
  take its place and be overwritten.
- doas.1, doas.conf.5: @DOAS_CONF@ is replaced with /etc/doas.conf, as
  upstream's Makefile does when it installs them.

Under PAM, the "persist" option is accepted but has no effect: doas asks
for the password each time.

## Updating

Copy the same files from a newer release, put /etc/doas.conf in place of
@DOAS_CONF@ in the manual pages, and carry the change to doas.c over if
upstream hasn't made it.

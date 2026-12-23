#!/bin/sh
#
# Untitled's sudo: administrators run commands as root with doas(1), and
# this hands it each of sudo's common uses, so habits and scripts that
# use sudo keep working.  Anything else is explained, not guessed at.  If
# the sudo package is installed, that runs instead.  See sudo(8).

if [ -x /usr/local/bin/sudo ]; then
	exec /usr/local/bin/sudo "$@"
fi

me=sudo

usage() {
	cat <<USAGE
usage: sudo [-n] [-u user] command [args]
       sudo [-n] [-u user] -s | -i [command]
       sudo -l [command] | -v | -k
Runs a command as root, or as user, with doas(1); see sudo(8).
USAGE
}

unsupported() {
	echo "$me: $1 isn't available: this sudo hands commands to doas(1), which doesn't have it." >&2
	if [ -n "$2" ]; then
		echo "$2" >&2
	fi
	exit 1
}

user='' shell='' login='' nflag='' list='' validate='' forget=''
while getopts ':u:p:siHnkKvlhbeEgSAP' opt; do
	case $opt in
	u)	user=$OPTARG ;;
	p)	;;	# doas asks for the password its own way
	s)	shell=1 ;;
	i)	login=1 ;;
	H)	;;	# doas sets HOME to the user's own already
	n)	nflag=-n ;;
	k|K)	forget=1 ;;
	v)	validate=1 ;;
	l)	list=1 ;;
	h)	usage; exit 0 ;;
	b)	unsupported -b "Run the command in the background with the shell's & instead." ;;
	e)	unsupported -e "Edit the file as root with: doas vi FILE" ;;
	E)	unsupported -E "doas keeps a few environment variables and sets the rest afresh; the keepenv and setenv options in doas.conf(5) change that." ;;
	g)	unsupported -g ;;
	S)	unsupported -S "doas asks for the password at the terminal." ;;
	A)	unsupported -A "doas asks for the password at the terminal." ;;
	P)	unsupported -P ;;
	:)	echo "$me: -$OPTARG needs a value" >&2; usage >&2; exit 1 ;;
	*)	echo "$me: there's no option -$OPTARG" >&2; usage >&2; exit 1 ;;
	esac
done
shift $((OPTIND - 1))

if [ -n "$list" ]; then
	if [ $# -gt 0 ]; then
		# Prints permit or deny; doas.conf is readable by wheel.
		exec doas -C /etc/doas.conf ${user:+-u "$user"} "$@"
	fi
	echo "Administrators, the members of the wheel group, may run any command as any user, with their own password; see /etc/doas.conf."
	case " $(id -Gn) " in
	*" wheel "*)	echo "You're an administrator." ;;
	*)		echo "You aren't an administrator." ;;
	esac
	exit 0
fi
if [ -n "$validate" ]; then
	exec doas $nflag true
fi
if [ $# -eq 0 ] && [ -n "$forget" ] && [ -z "$shell$login" ]; then
	# doas doesn't remember passwords, so there's nothing to forget.
	exit 0
fi

if [ -n "$shell$login" ]; then
	if [ $# -eq 0 ]; then
		if [ -n "$login" ]; then
			# A login shell, as the user, in their home folder.
			exec doas $nflag ${user:+-u "$user"} -S
		fi
		exec doas $nflag ${user:+-u "$user"} -s
	fi
	exec doas $nflag ${user:+-u "$user"} "${SHELL:-/bin/sh}" -c "$*"
fi

if [ $# -eq 0 ]; then
	usage >&2
	exit 1
fi
exec doas $nflag ${user:+-u "$user"} "$@"

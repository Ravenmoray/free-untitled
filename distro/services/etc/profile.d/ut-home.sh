# Signing in without a password, as over SSH with a key, leaves an
# encrypted home folder locked: pam_ut_home(8) has no password to open
# it with, so it sets UT_HOME_LOCKED.  Ask for the password once here,
# so nobody has to know to run 'ut encryption unlock'.  The home folder
# locks again when the last session signs out.
if [ "${UT_HOME_LOCKED-}" = 1 ]; then
	unset UT_HOME_LOCKED
	if [ -t 0 ] && [ -t 2 ] && command -v ut > /dev/null 2>&1; then
		echo "Type your password to unlock your home folder, or press Control-C to go on without it." >&2
		# Control-C ends ut, and not the rest of the sign-in.
		trap 'echo >&2' INT
		if ut encryption unlock "$(id -un)"; then
			cd "$HOME" || :
		fi
		trap - INT
	fi
fi

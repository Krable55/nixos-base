from pathlib import Path

path = Path("bridge/lg.py")
source = path.read_text()
old_state = "        self._left_app = (None, 0.0)   # (LG id, when) the last app that went to an empty screen\n"
new_state = old_state + "        self._home_redirect_at = 0.0    # second Home press within 3 s leaves LG Home open\n"
old_return = """        return (bool(came) and came not in (self.app_id, DEVMODE_APP) and not NOTHING.match(came)
                and not self._extending and time.monotonic() >= self.quiet_until)
"""
new_return = """        if came == self.app_id and LG_HOME.match(now):
            current = time.monotonic()
            if current - self._home_redirect_at < 3:
                self._home_redirect_at = 0.0
                self._note("second Home press, left LG Home open")
                return False
            self._home_redirect_at = current
        return (bool(came) and came != DEVMODE_APP and not NOTHING.match(came)
                and not self._extending and time.monotonic() >= self.quiet_until)
"""
assert source.count(old_state) == 1
assert source.count(old_return) == 1
path.write_text(source.replace(old_state, new_state).replace(old_return, new_return))

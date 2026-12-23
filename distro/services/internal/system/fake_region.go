package system

import "fmt"

// fakeRegion is Fake's time zone, keyboard and setup state.
type fakeRegion struct {
	zone      string
	keyboard  string
	setupDone bool
}

// fakeZones stand in for zone.tab: a few zones, one used by several
// countries, so searching by country can be tested.
var fakeZones = []TimeZone{
	{Name: "UTC"},
	{Name: "America/New_York", Countries: []string{"United States"}},
	{Name: "America/Sao_Paulo", Countries: []string{"Brazil"}},
	{Name: "Asia/Tokyo", Countries: []string{"Japan"}},
	{Name: "Australia/Sydney", Countries: []string{"Australia"}},
	{Name: "Europe/Berlin", Countries: []string{"Germany"}},
	{Name: "Europe/London", Countries: []string{"Britain (UK)", "Guernsey", "Isle of Man", "Jersey"}},
	{Name: "Europe/Oslo", Countries: []string{"Norway"}},
}

func (f *Fake) TimeZone() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.region.zone, nil
}

func (f *Fake) SetTimeZone(zone string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if zone != "" && !f.knownZone(zone) {
		return fmt.Errorf("there is no time zone called %q", zone)
	}
	f.region.zone = zone
	return nil
}

func (f *Fake) knownZone(zone string) bool {
	for _, z := range fakeZones {
		if z.Name == zone {
			return true
		}
	}
	return false
}

func (f *Fake) TimeZones() ([]TimeZone, error) {
	return append([]TimeZone(nil), fakeZones...), nil
}

func (f *Fake) Keyboard() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.region.keyboard == "" {
		return "us", nil
	}
	return f.region.keyboard, nil
}

func (f *Fake) SetKeyboard(id string) error {
	k, ok := FindKeyboard(id)
	if !ok {
		return fmt.Errorf("there is no keyboard layout %q", id)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.region.keyboard = k.ID
	if id == "us" {
		delete(f.rc, "keymap")
	} else {
		f.rc["keymap"] = k.Keymap
	}
	return nil
}

func (f *Fake) SetupDone() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.region.setupDone, nil
}

func (f *Fake) SetSetupDone(done bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.region.setupDone = done
	return nil
}

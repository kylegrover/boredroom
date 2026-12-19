package engine

import "testing"

func TestOutlineCoordinates(t *testing.T) {
	for _, bad := range []string{
		`{"name":"Two","lat":0}`, `{"name":"Two","lat":91,"lon":0}`, `{"name":"Two","lat":0,"lon":-181}`,
		`{"name":"Two","aliases":["ÓNE!"],"lat":0,"lon":0}`, `{"name":"One","lat":0,"lon":0}`,
	} {
		if _, err := parsePlaces([]byte(`[{"name":"One","lat":0,"lon":0},` + bad + "]")); err == nil {
			t.Error(bad)
		}
	}
	for _, tc := range []struct {
		from, to OutlinePoint
		km       int
		dir      string
	}{
		{OutlinePoint{"", 0, -179}, OutlinePoint{"", 0, 179}, 222, "W"},
		{OutlinePoint{"", 51.5074, -0.1278}, OutlinePoint{"", 48.8566, 2.3522}, 344, "SE"},
		{OutlinePoint{"", 0, 0}, OutlinePoint{"", 0, 180}, 20015, ""},
		{OutlinePoint{"", 0, 0}, OutlinePoint{"", 0, 0}, 0, ""},
	} {
		if got := bearing(tc.from, tc.to); got.KM != tc.km || got.Direction != tc.dir {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
}

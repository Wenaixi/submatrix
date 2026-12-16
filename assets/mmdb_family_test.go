package assets

import "testing"

// r8glue-3 回归：DatabaseType 按族匹配（Contains/前缀），
// Country 族 / ASN 族互不穿越，空类型不放行。
func TestMMDBDatabaseTypeInFamily(t *testing.T) {
	cases := []struct {
		dbType string
		family string
		want   bool
	}{
		{"GeoLite2-Country", "Country", true},
		{"GeoLite2-City", "Country", false}, // City 不含 Country 也不以 Country 前缀开头 → 拒
		{"GeoLite2-ASN", "ASN", true},
		{"GeoLite2-ASN", "Country", false},
		{"GeoLite2-Country", "ASN", false},
		{"", "Country", false},
		{"", "ASN", false},
		{"SomeASNThing", "ASN", true},       // Contains
		{"SomeCountryThing", "Country", true}, // Contains
		{"GeoIP2-Country", "Country", true},
		{"whatever", "Bogus", false},
	}
	for _, c := range cases {
		if got := mmdbDatabaseTypeInFamily(c.dbType, c.family); got != c.want {
			t.Errorf("mmdbDatabaseTypeInFamily(%q,%q)=%v want %v", c.dbType, c.family, got, c.want)
		}
	}
}

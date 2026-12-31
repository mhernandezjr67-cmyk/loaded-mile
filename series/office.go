package series

import "strings"

// From the operational guide, chapter 6.3 (January 2025). Where the ambulance is
// garaged decides, except for Railroad Medicare.
var offices = []struct {
	states string
	Office
}{
	{"AR CO LA MS NM OK TX", Office{"Novitas Solutions (JH)", "855-340-5975", "833-200-9268", "JL/JH Prior Authorization Requests (say: JH), PO Box 3702, Mechanicsburg, PA 17055"}},
	{"DC DE MD NJ PA", Office{"Novitas Solutions (JL)", "855-340-5975", "833-200-9268", "JL/JH Prior Authorization Requests (say: JL), PO Box 3702, Mechanicsburg, PA 17055"}},
	{"AL GA TN", Office{"Palmetto GBA (JJ)", "877-567-7271", "803-462-7313", "JJ MAC Prior Auth, P.O. Box 100212, Columbia, SC 29202-3212"}},
	{"NC SC VA WV", Office{"Palmetto GBA (JM)", "855-696-0705", "803-462-2702", "JM MAC Prior Auth, PO Box 100212, Columbia, SC 29202-3212"}},
	{"FL PR VI", Office{"First Coast Service Options (JN)", "855-340-5975", "855-815-3065", "JN Prior Authorization, P.O. Box 3033, Mechanicsburg, PA 17055"}},
	{"IA KS MO NE", Office{"WPS Government Health Administrators (J5)", "866-518-3285", "608-327-8514", "ATTN: Medical Review, PO Box 7953, Madison, WI 53707-7953"}},
	{"IN MI", Office{"WPS Government Health Administrators (J8)", "866-234-7331", "608-327-8515", "ATTN: Medical Review, PO Box 7954, Madison, WI 53707-7954"}},
	{"IL MN WI", Office{"National Government Services (J6)", "866-234-7340", "717-565-3840", "Attn: Medical Review PAR, PO Box 7108, Indianapolis, IN 46207-7108"}},
	{"CT ME MA NH NY RI VT", Office{"National Government Services (JK)", "866-837-0241", "315-442-4178", "Attn: Medical Review PAR, PO Box 7108, Indianapolis, IN 46207-7108"}},
	{"AS CA GU HI MP NV", Office{"Noridian Healthcare Solutions (JE)", "855-609-9960", "701-433-3024", "Part B Prior Authorization; the box number depends on the state, see the guide"}},
	{"AK AZ ID MT ND OR SD UT WA WY", Office{"Noridian Healthcare Solutions (JF)", "877-908-8431", "701-433-3024", "Part B Prior Authorization; the box number depends on the state, see the guide"}},
	{"KY", Office{"CGS (J15)", "866-276-9558", "615-664-5934", "PO Box 20203, Nashville, TN 37202"}},
	{"OH", Office{"CGS (J15)", "866-276-9558", "615-664-5937", "PO Box 20203, Nashville, TN 37202"}},
}

var railroadOffice = Office{"Railroad Medicare", "888-355-9165", "803-462-2632", "RRB RSNAT, P.O. Box 17089, Augusta, GA 30903-001"}

func officeFor(state string, railroad bool) (Office, bool) {
	if railroad {
		return railroadOffice, true
	}
	for _, o := range offices {
		if len(state) == 2 && strings.Contains(o.states, state) && !strings.Contains(state, " ") {
			return o.Office, true
		}
	}
	return Office{}, false
}

package rules

// Settings is what belongs to the agency and not to one mission.
type Settings struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Contact string `json:"contact"` // who answers questions about the packet
	Zone    string `json:"zone"`    // such as America/Chicago

	// The agency's own rules for pay, the same as on any other day.
	OverAfter   int    `json:"over_after"`   // hours in a work period before overtime begins, such as 40
	PeriodDays  int    `json:"period_days"`  // 7, or up to 28 for fire departments (29 USC 207(k))
	PeriodFirst string `json:"period_first"` // the first day of any work period
	ExemptOver  bool   `json:"exempt_over"`  // the agency pays salaried people for hours beyond it
	PolicyFile  string `json:"policy_file"`  // the written pay policy

	// Backfill is "half" when only what overtime adds to the usual pay is claimed, and "whole"
	// when the regional office has confirmed that all of the overtime hour is paid.
	Backfill string `json:"backfill"`
}

// Mission is one State Mission Assignment.
type Mission struct {
	Name    string `json:"name"`
	SMA     string `json:"sma"`   // its number
	Star    string `json:"star"`  // the number of the request it answers
	Place   string `json:"place"` // where the work was
	Work    string `json:"work"`  // what was done, for the invoice
	Office  Office `json:"office"`
	From    string `json:"from"`  // the period of the assignment, local time
	Until   string `json:"until"` // empty while it is open
	SMAFile string `json:"sma_file"`
	Tasking string `json:"tasking_file"`

	MealCents    int64 `json:"meal_cents"`    // a day, where the place has its own rate; 0 for the usual one
	LodgingCents int64 `json:"lodging_cents"` // a night
	RoomBlock    bool  `json:"room_block"`    // the assignment allows rooms for the group

	// Whether patients carried on this mission may be billed. The guide does not say, so
	// somebody has to ask, and until then nobody should.
	Patients string `json:"patients"` // "", "bill" or "not"
	Told     string `json:"patients_told_by"`

	Units  []Unit   `json:"units"`
	People []Person `json:"people"`
	Off    string   `json:"called_off"` // why nobody went
}

// Office is the regional coordination office the packet goes to.
type Office struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Unit is a vehicle or a piece of equipment.
type Unit struct {
	ID        string `json:"unit_id"` // such as Medic 4
	Kind      string `json:"kind"`    // bls, als, micu, ambus, other, rental
	Make      string `json:"make"`
	Model     string `json:"model"`
	Year      int    `json:"year"`
	Code      string `json:"fema_code"`  // for other
	RateCents int64  `json:"rate_cents"` // an hour, for other
	Granted   bool   `json:"granted"`    // bought with state or federal money, so its hours are not paid
}

// Person is somebody who went. Moments are local time, YYYY-MM-DDTHH:MM.
type Person struct {
	ID          string `json:"person_id"` // the name the sign-in knows
	Name        string `json:"name"`
	Role        string `json:"role"`
	Pay         string `json:"pay"` // hourly, salary, volunteer, clinician
	HourlyCents int64  `json:"hourly_cents"`
	SalaryCents int64  `json:"salary_cents"` // a year
	Fringe      int64  `json:"fringe"`       // benefits in hundredths of a percent of the pay
	FringeOver  int64  `json:"fringe_over"`  // the same on overtime
	From        string `json:"from"`         // called out
	Until       string `json:"until"`        // home, and the vehicle ready again; empty while away
}

// Diary is what one person wrote on a mission. Days of it are printed as ICS-214 forms.
type Diary struct {
	Spans  []Span   `json:"spans"`
	Acts   []Act    `json:"acts"`
	Checks []Check  `json:"checks"`
	Nights []Night  `json:"nights"`
	Meals  []Meals  `json:"meals"`
	Signed []Sign   `json:"signed"`
	Seen   []string `json:"seen,omitempty"` // what came already, by op_id
}

// Span is time worked. Open while To is empty.
type Span struct {
	ID   string `json:"id"`
	From string `json:"from"`
	To   string `json:"to"`
	Unit string `json:"unit_id"` // the vehicle that was used in that time
}

// Act is one line of the day.
type Act struct {
	ID   string `json:"id"`
	At   string `json:"at"`
	What string `json:"what"`
}

// Check is the daily look at a vehicle.
type Check struct {
	Day  string `json:"day"`
	Unit string `json:"unit_id"`
	OK   bool   `json:"ok"`
	Note string `json:"note"`
}

// Night is where somebody slept.
type Night struct {
	Day   string `json:"day"`
	Hotel string `json:"hotel"`
	Room  string `json:"room"`
}

// Meals says that the camp gave all three meals of a day.
type Meals struct {
	Day   string `json:"day"`
	Given bool   `json:"given"`
}

// Sign is a day signed by the person. Of is what the day said then: when it says something else
// now, the signature does not count.
type Sign struct {
	Day string `json:"day"`
	By  string `json:"by"`
	At  string `json:"at"`
	Of  string `json:"of"`
}

// Receipt is money spent.
type Receipt struct {
	ID        string   `json:"receipt_id"`
	Kind      string   `json:"kind"`
	Vendor    string   `json:"vendor"`
	Place     string   `json:"place"`
	Day       string   `json:"day"`
	Cents     int64    `json:"cents"`
	LessCents int64    `json:"less_cents"` // what is on it that the state does not pay
	Items     string   `json:"items"`      // what was bought, and what for
	Itemized  bool     `json:"itemized"`
	Paid      bool     `json:"paid"` // it shows that it was paid, with nothing left to pay
	People    []string `json:"people"`
	File      string   `json:"file"`
	Why       string   `json:"why"` // a reason where one is needed

	// A hotel.
	Room       string `json:"room"`
	Until      string `json:"until"`       // the day they left, or the end of a rental
	NightCents int64  `json:"night_cents"` // the rate without tax
	Group      bool   `json:"group"`

	// Others.
	Economy   bool   `json:"economy"`
	Uniform   bool   `json:"uniform"`
	Agreement string `json:"agreement"` // a file: the rental agreement or the contract
	Unit      string `json:"unit_id"`
	Insurer   string `json:"insurer"`    // for damage: told, not_told, none
	Deduct    int64  `json:"deductible"` // cents
	Response  bool   `json:"by_response"`
	By        string `json:"by"` // who wrote it down
}

// Drive is a trip in somebody's own car.
type Drive struct {
	ID     string `json:"drive_id"`
	Person string `json:"person_id"`
	Day    string `json:"day"`
	From   string `json:"from"`
	To     string `json:"to"`
	Miles  int64  `json:"miles"` // tenths
	Map    string `json:"map"`   // the link or the file that shows the way
}

// Home is a day worked at home in the same work period, because overtime depends on it.
type Home struct {
	Person  string `json:"person_id"`
	Day     string `json:"day"`
	Minutes int    `json:"minutes"`
}

// Backfill is a shift that somebody else worked for a person who was away.
type Backfill struct {
	ID          string `json:"backfill_id"`
	For         string `json:"for"` // person_id
	Name        string `json:"name"`
	Day         string `json:"day"`
	Minutes     int    `json:"minutes"`
	Over        int    `json:"over_minutes"`
	HourlyCents int64  `json:"hourly_cents"`
	Fringe      int64  `json:"fringe_over"`
	Sheet       bool   `json:"sheet"` // the supervisor signed the timesheet
	File        string `json:"file"`  // pay stub and timesheet
}

// Stub is proof that somebody was paid.
type Stub struct {
	ID     string `json:"stub_id"`
	Person string `json:"person_id"`
	From   string `json:"from"`
	Until  string `json:"until"`
	File   string `json:"file"`
}

// Book is a mission with everything that belongs to it.
type Book struct {
	Settings Settings          `json:"settings"`
	Mission  Mission           `json:"mission"`
	Diaries  map[string]*Diary `json:"diaries"`
	Receipts []Receipt         `json:"receipts"`
	Drives   []Drive           `json:"drives"`
	Home     []Home            `json:"home"`
	Backfill []Backfill        `json:"backfill"`
	Stubs    []Stub            `json:"stubs"`
}

// Line is one line of the packet.
type Line struct {
	Key    string   `json:"key"`
	Tab    string   `json:"tab"` // labor, backfill, meals, drives, equipment, or a kind of receipt
	Day    string   `json:"day"`
	Who    string   `json:"who"`
	What   string   `json:"what"`
	Min    int      `json:"minutes,omitempty"`
	Over   int      `json:"over_minutes,omitempty"`
	Rate   int64    `json:"rate_cents,omitempty"`
	Fringe int64    `json:"fringe_cents,omitempty"`
	Cents  int64    `json:"cents"`            // with the benefits
	Needs  []string `json:"needs,omitempty"`  // it can not be claimed before
	Notes  []string `json:"notes,omitempty"`  // worth a look
	Files  []string `json:"files,omitempty"`  // that go with it
	Spans  []Span   `json:"-"`                // of the day, for the form
	Person string   `json:"person,omitempty"` // person_id
}

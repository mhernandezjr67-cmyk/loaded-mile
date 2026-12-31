// Package rule is the HIPAA Security Rule for a billing company, point by point: 45 CFR 164.308 to 164.316. A billing
// company is a business associate, and the rule binds it directly (45 CFR 164.302 and 164.104(b)).
package rule

// How a point's words were read.
const (
	Two   = "two"   // the words are the same in two places that quote the rule
	One   = "one"   // one place quotes them
	Title = "title" // only its number and title were seen. What it asks is said in our own words
)

// Read says it for people.
var Read = map[string]string{
	Two:   "Read as quoted in two security projects that agree (ComplianceAsCode and Prowler). The Code of Federal Regulations itself did not open here.",
	One:   "Read as quoted in one security project (ComplianceAsCode or Prowler). The Code of Federal Regulations itself did not open here.",
	Title: "Only the number and the title were checked. What it asks is in our own words, from general knowledge. Read it before you rely on it.",
}

// Need of a point.
const (
	Standard    = "standard"    // the general duty over the points below it
	Required    = "required"    // it has to be done
	Addressable = "addressable" // do it, or write down why something else is reasonable (45 CFR 164.306(d)(3))
)

// Point is one duty.
type Point struct {
	Ref   string   `json:"ref"`
	Title string   `json:"title"`
	Need  string   `json:"need"`
	Words string   `json:"words"` // the rule's, or ours when read is title
	Read  string   `json:"read"`
	Here  string   `json:"here"` // what it means for a company that bills for ambulances
	By    []string `json:"by"`   // the checks, duties and lists that show it: see package work
}

// URL of the section a point is in.
func (p Point) URL() string { return "https://www.ecfr.gov/current/title-45/section-" + p.Ref[:7] }

// Points is the whole list, in the order of the rule.
var Points = []Point{
	{"164.308(a)(1)(i)", "Security management process", Standard, "Have rules that prevent, notice, limit and repair breaches of security.", Title, "The four points below, done and written down.", []string{"risk_list", "risks", "log_read"}},
	{"164.308(a)(1)(ii)(A)", "Risk analysis", Required, "Conduct an accurate and thorough assessment of the potential risks and vulnerabilities to the confidentiality, integrity, and availability of electronic protected health information held by the covered entity or business associate.", One, "A list of what could go wrong with patients' records, how likely it is and how bad it would be. It is the first paper anyone asks for after a breach.", []string{"risk_analysis", "risk_list"}},
	{"164.308(a)(1)(ii)(B)", "Risk management", Required, "Implement security measures sufficient to reduce risks and vulnerabilities to a reasonable and appropriate level to comply with § 164.306(a).", Two, "For each risk: what is done about it, by whom and by when.", []string{"risks"}},
	{"164.308(a)(1)(ii)(C)", "Sanction policy", Required, "Say what happens to someone on the staff who breaks the rules, and do it.", Title, "A written policy that the staff have signed.", []string{"policy:sanctions", "agreement"}},
	{"164.308(a)(1)(ii)(D)", "Information system activity review", Required, "Implement procedures to regularly review records of information system activity, such as audit logs, access reports, and security incident tracking reports.", Two, "Somebody looks at the alerts, the log and the uses of emergency access, and writes down that they did.", []string{"log_read", "alerts", "emergencies"}},
	{"164.308(a)(2)", "Assigned security responsibility", Standard, "Name the one person who is responsible for all of this.", Title, "The security official, by name, in the settings here.", []string{"official"}},
	{"164.308(a)(3)(i)", "Workforce security", Standard, "Implement policies and procedures to ensure that all members of its workforce have appropriate access to electronic protected health information, … and to prevent those workforce members who do not have access … from obtaining access to electronic protected health information.", Two, "Each person sees only the agencies and the parts of the program that their job needs.", []string{"jobs", "people_review", "policy:access"}},
	{"164.308(a)(3)(ii)(A)", "Authorization and/or supervision", Addressable, "Implement procedures for the authorization and/or supervision of workforce members who work with electronic protected health information or in locations where it might be accessed.", Two, "Only a manager adds people, and every addition is in the log with a name.", []string{"jobs"}},
	{"164.308(a)(3)(ii)(B)", "Workforce clearance procedure", Addressable, "Implement procedures to determine that the access of a workforce member to electronic protected health information is appropriate.", One, "References or a background check before the first sign-in.", []string{"clearance"}},
	{"164.308(a)(3)(ii)(C)", "Termination procedures", Addressable, "Implement procedures for terminating access to electronic protected health information when the employment of, or other arrangement with, a workforce member ends …", One, "Somebody who leaves is removed the same day. That ends every open screen at once.", []string{"left_open", "idle_people"}},
	{"164.308(a)(4)(i)", "Information access management", Standard, "Implement policies and procedures for authorizing access to electronic protected health information that are consistent with the applicable requirements of subpart E of this part.", Two, "Jobs decide who may see what. A person gets no more than the job.", []string{"jobs", "people_review", "policy:access"}},
	{"164.308(a)(4)(ii)(A)", "Isolating health care clearinghouse functions", Required, "If a health care clearinghouse is part of a larger organization, the clearinghouse must implement policies and procedures that protect the electronic protected health information of the clearinghouse from unauthorized access by the larger organization.", One, "Only for a company with a clearinghouse of its own. One that sends its claims through somebody else's writes down that this is not for them.", []string{"decision"}},
	{"164.308(a)(4)(ii)(B)", "Access authorization", Addressable, "Implement policies and procedures for granting access to electronic protected health information.", One, "A manager gives a job at an agency, after typing a fresh code.", []string{"jobs"}},
	{"164.308(a)(4)(ii)(C)", "Access establishment and modification", Addressable, "Implement policies and procedures that, based upon the covered entity's or the business associate's access authorization policies, establish, document, review, and modify a user's right of access to a workstation, transaction, program, or process.", One, "Four times a year somebody reads the list of who may do what, and strikes what is not needed any more.", []string{"people_review", "idle_people"}},
	{"164.308(a)(5)(i)", "Security awareness and training", Standard, "Train everybody who works here, the managers too.", Title, "A course at the start and once a year, with the day written down.", []string{"training"}},
	{"164.308(a)(5)(ii)(A)", "Security reminders", Addressable, "Periodic security updates.", One, "A short message to everyone, such as one about a new kind of false email.", []string{"reminder"}},
	{"164.308(a)(5)(ii)(B)", "Protection from malicious software", Addressable, "Procedures for guarding against, detecting, and reporting malicious software.", Two, "Every computer has its protection on and its updates in. Somebody looks.", []string{"malware", "devices"}},
	{"164.308(a)(5)(ii)(C)", "Log-in monitoring", Addressable, "Procedures for monitoring log-in attempts and reporting discrepancies.", Two, "The sign-in counts wrong tries, locks after five, and raises an alert.", []string{"alerts", "log_read"}},
	{"164.308(a)(5)(ii)(D)", "Password management", Addressable, "Procedures for creating, changing, and safeguarding passwords.", One, "The sign-in refuses weak passwords, keeps none in plain form, and always asks for a second proof.", []string{"two_steps"}},
	{"164.308(a)(6)(i)", "Security incident procedures", Standard, "Implement policies and procedures to address security incidents.", One, "The staff know whom to tell, and what was told is written down.", []string{"policy:incidents", "incidents"}},
	{"164.308(a)(6)(ii)", "Response and reporting", Required, "Identify and respond to suspected or known security incidents; mitigate, to the extent practicable, harmful effects of security incidents that are known to the covered entity or business associate; and document security incidents and their outcomes.", Two, "Each incident gets what was done, whether patients' records got out, and an end. If they did, it becomes a breach in the part privacy.", []string{"incidents", "breaches", "alarms"}},
	{"164.308(a)(7)(i)", "Contingency plan", Standard, "Establish (and implement as needed) policies and procedures for responding to an emergency or other occurrence (for example, fire, vandalism, system failure, and natural disaster) that damages systems that contain electronic protected health information.", Two, "What happens when the server burns down, on paper, and tried.", []string{"restore", "plan_tried"}},
	{"164.308(a)(7)(ii)(A)", "Data backup plan", Required, "Establish and implement procedures to create and maintain retrievable exact copies of electronic protected health information.", Two, "The program makes an encrypted copy of everything by itself. A second one lies somewhere else.", []string{"backup", "second_copy"}},
	{"164.308(a)(7)(ii)(B)", "Disaster recovery plan", Required, "Establish (and implement as needed) procedures to restore any loss of data.", One, "A copy is put on an empty server every day and compared row by row.", []string{"restore"}},
	{"164.308(a)(7)(ii)(C)", "Emergency mode operation plan", Required, "Establish (and implement as needed) procedures to enable continuation of critical business processes for protection of the security of electronic protected health information while operating in emergency mode.", One, "How the work goes on without the program for a day or a week, and still safely.", []string{"policy:emergency", "plan_tried"}},
	{"164.308(a)(7)(ii)(D)", "Testing and revision procedures", Addressable, "Try the plans for emergencies now and then, and correct them.", Title, "The program tries its copies by itself. Once a year the people try the rest.", []string{"restore", "plan_tried"}},
	{"164.308(a)(7)(ii)(E)", "Applications and data criticality analysis", Addressable, "Decide which programs and which records have to come back first.", Title, "A short list: what cannot wait an hour, a day, a week.", []string{"plan_tried"}},
	{"164.308(a)(8)", "Evaluation", Standard, "Perform a periodic technical and nontechnical evaluation, based initially upon the standards implemented under this rule and, subsequently, in response to environmental or operational changes affecting the security of electronic protected health information.", Two, "Once a year, and after a big change, somebody goes through this whole list.", []string{"evaluation"}},
	{"164.308(b)(1)", "Business associate contracts and other arrangements", Standard, "A covered entity may permit a business associate to create, receive, maintain, or transmit electronic protected health information on the covered entity's behalf only if the covered entity obtains satisfactory assurances, … that the business associate will appropriately safeguard the information.", One, "Every ambulance agency has signed a business associate contract with us before the first trip comes in.", []string{"contracts"}},
	{"164.308(b)(3)", "Written contract or other arrangement", Required, "Put those assurances in a written contract.", Title, "The same with everybody who gets patients' records from us: the clearinghouse, the mail house, the one who hosts the server.", []string{"contracts"}},
	{"164.310(a)(1)", "Facility access controls", Standard, "Implement policies and procedures to limit physical access to its electronic information systems and the facility or facilities in which they are housed, while ensuring that properly authorized access is allowed.", One, "Who has a key to the office, and where the server stands.", []string{"walk"}},
	{"164.310(a)(2)(i)", "Contingency operations", Addressable, "Establish (and implement as needed) procedures that allow facility access in support of restoration of lost data under the disaster recovery plan and emergency mode operations plan in the event of an emergency.", One, "Who gets in, and how, when the building is closed.", []string{"plan_tried"}},
	{"164.310(a)(2)(ii)", "Facility security plan", Addressable, "Protect the building and the machines in it from strangers, tampering and theft.", Title, "Locks, alarms, a clean desk.", []string{"walk"}},
	{"164.310(a)(2)(iii)", "Access control and validation procedures", Addressable, "Implement procedures to control and validate a person's access to facilities based on their role or function, including visitor control, and control of access to software programs for testing and revision.", One, "Visitors sign in and are not left alone.", []string{"walk"}},
	{"164.310(a)(2)(iv)", "Maintenance records", Addressable, "Implement policies and procedures to document repairs and modifications to the physical components of a facility which are related to security (for example, hardware, walls, doors, and locks).", One, "A new lock or door is written down.", []string{"walk"}},
	{"164.310(b)", "Workstation use", Standard, "Implement policies and procedures that specify the proper functions to be performed, the manner in which those functions are to be performed, and the physical attributes of the surroundings of a specific workstation or class of workstation that can access electronic protected health information.", One, "How people work at home and in the office: no shared screens, nobody looking over a shoulder.", []string{"policy:workplace"}},
	{"164.310(c)", "Workstation security", Standard, "Implement physical safeguards for all workstations that access electronic protected health information, to restrict access to authorized users.", One, "Each computer and phone is on the list, encrypted and locked.", []string{"devices"}},
	{"164.310(d)(1)", "Device and media controls", Standard, "Implement policies and procedures that govern the receipt and removal of hardware and electronic media that contain electronic protected health information into and out of a facility, and the movement of these items within the facility.", One, "The list of devices says who has each one.", []string{"devices"}},
	{"164.310(d)(2)(i)", "Disposal", Required, "Say how records, and the machines they lay on, are destroyed in the end.", Title, "A device that goes away is wiped or shredded first, with the proof written down.", []string{"devices", "policy:disposal"}},
	{"164.310(d)(2)(ii)", "Media re-use", Required, "Take the records off a disk before somebody else uses it.", Title, "The same for a laptop that goes to the next person.", []string{"devices"}},
	{"164.310(d)(2)(iii)", "Accountability", Addressable, "Maintain a record of the movements of hardware and electronic media and any person responsible therefore.", One, "Who had which device, and when. Nothing on the list is ever erased.", []string{"devices"}},
	{"164.310(d)(2)(iv)", "Data backup and storage", Addressable, "Make an exact copy, when one is needed, before a machine is moved.", Title, "The program's own copies are never older than a day.", []string{"backup"}},
	{"164.312(a)(1)", "Access control", Standard, "Implement technical policies and procedures for electronic information systems that maintain electronic protected health information to allow access only to those persons or software programs that have been granted access rights.", Two, "One sign-in stands in front of every part and refuses what a job does not include.", []string{"jobs", "two_steps"}},
	{"164.312(a)(2)(i)", "Unique user identification", Required, "Assign a unique name and/or number for identifying and tracking user identity.", Two, "Everybody has a user ID of their own. Shared ones do not exist.", []string{"two_steps"}},
	{"164.312(a)(2)(ii)", "Emergency access procedure", Required, "Establish (and implement as needed) procedures for obtaining necessary electronic protected health information during an emergency.", Two, "Emergency access opens one agency for an hour, with a written reason, and tells the owner.", []string{"emergencies"}},
	{"164.312(a)(2)(iii)", "Automatic logoff", Addressable, "Implement electronic procedures that terminate an electronic session after a predetermined time of inactivity.", One, "A screen nobody uses is signed out and covered.", []string{"logoff"}},
	{"164.312(a)(2)(iv)", "Encryption and decryption", Addressable, "Implement a mechanism to encrypt and decrypt electronic protected health information.", Two, "Backups are encrypted by the program. The disks of the server and of each laptop have to be encrypted by whoever sets them up.", []string{"disk", "devices"}},
	{"164.312(b)", "Audit controls", Standard, "Implement hardware, software, and/or procedural mechanisms that record and examine activity in information systems that contain or use electronic protected health information.", Two, "Every look at a patient is a line in the log.", []string{"log_whole", "log_read"}},
	{"164.312(c)(1)", "Integrity", Standard, "Implement policies and procedures to protect electronic protected health information from improper alteration or destruction.", Two, "Books and logs are only ever added to.", []string{"log_whole", "restore"}},
	{"164.312(c)(2)", "Mechanism to authenticate electronic protected health information", Addressable, "Implement electronic mechanisms to corroborate that electronic protected health information has not been altered or destroyed in an unauthorized manner.", Two, "Each line of the log carries the fingerprint of the one before it, and every copy is compared row by row.", []string{"log_whole", "restore"}},
	{"164.312(d)", "Person or entity authentication", Standard, "Implement procedures to verify that a person or entity seeking access to electronic protected health information is the one claimed.", Two, "A password and a code from the phone, or a passkey.", []string{"two_steps"}},
	{"164.312(e)(1)", "Transmission security", Standard, "Implement technical security measures to guard against unauthorized access to electronic protected health information that is being transmitted over an electronic communications network.", Two, "Every page is reached over HTTPS.", []string{"https"}},
	{"164.312(e)(2)(i)", "Integrity controls", Addressable, "Implement security measures to ensure that electronically transmitted electronic protected health information is not improperly modified without detection until disposed of.", Two, "HTTPS notices a changed byte. Claim files are answered with their own count.", []string{"https"}},
	{"164.312(e)(2)(ii)", "Encryption", Addressable, "Implement a mechanism to encrypt electronic protected health information whenever deemed appropriate.", Two, "HTTPS for pages and SFTP for claim files. No patient's name goes into plain email.", []string{"https", "policy:sending"}},
	{"164.314(a)(1)", "Business associate contracts or other arrangements", Standard, "The contract has to say what this part of the rule asks.", Title, "The list of contracts here asks for each clause.", []string{"contracts"}},
	{"164.314(a)(2)(i)", "Business associate contracts", Required, "It has to say that we follow this rule, that whoever works for us does too, and that we report security incidents and breaches to the agency.", Title, "The same list. The days to report a breach are in each agency's contract.", []string{"contracts"}},
	{"164.314(a)(2)(iii)", "Business associate contracts with subcontractors", Required, "The requirements of paragraphs (a)(2)(i) and (a)(2)(ii) of this section apply to the contract or other arrangement between a business associate and a subcontractor.", One, "The same clauses with everyone who works for us and sees records.", []string{"contracts"}},
	{"164.316(a)", "Policies and procedures", Standard, "Have written policies for all of the above that fit the company.", Title, "The list of policies here, each approved by a person.", []string{"policy"}},
	{"164.316(b)(1)", "Documentation", Standard, "Keep the policies, and a record of what the rule asks to be written down.", Title, "This program is that record.", []string{"policy", "kept"}},
	{"164.316(b)(2)(i)", "Time limit", Required, "Keep them 6 years from the day they were made, or were last in effect.", Title, "Nothing here can be deleted.", []string{"kept"}},
	{"164.316(b)(2)(ii)", "Availability", Required, "The people who have to follow them can read them.", Title, "Each policy says where its text lies.", []string{"policy"}},
	{"164.316(b)(2)(iii)", "Updates", Required, "Read them again from time to time, and change them when something changed.", Title, "Once a year. A policy that nobody has read for a year is on the list of things to do.", []string{"policy", "evaluation"}},
}

// Clause is something a business associate contract has to hold (45 CFR 164.504(e)(2) and 164.314(a)(2)).
type Clause struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// Clauses are from general knowledge. Neither section opened here.
var Clauses = []Clause{
	{"uses", "What we may use and pass on, and nothing else"},
	{"safeguards", "We follow the Security Rule"},
	{"report", "We report breaches, security incidents and uses the contract does not allow"},
	{"helpers", "Whoever works for us and sees records agrees to the same"},
	{"rights", "Patients get their records, corrections and lists of who got them"},
	{"books", "The government may read our books on this"},
	{"end", "At the end the records go back or are destroyed"},
	{"breach_of_contract", "They may end the contract when we break it"},
}

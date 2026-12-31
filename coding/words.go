package coding

import (
	"fmt"
	"regexp"
	"strings"
)

// kind says what sort of thing an entry in the word list is, because each may
// be used differently.
type kind int

const (
	symptom   kind = iota // what the patient feels or the crew sees; can be coded from the crew's words
	illness               // a diagnosis; a crew's guess is not one, so it needs the chart's impression or someone who made it
	chronic               // a lasting condition; "history of" still means the patient has it
	status                // how the patient lives: oxygen, dialysis, bed-confined
	cause                 // how it happened; never the main code
	necessity             // a fact about why an ambulance was needed; no code of its own
)

// entry is one thing the reader knows, the ways crews write it, and its code.
type entry struct {
	id   string
	kind kind
	re   *regexp.Regexp
	code string // empty when a person or a rule has to choose
	rank int    // how much it says about why the ambulance came; higher first
	hint string // for a person, when there is no code
}

// The patterns run on lower-case text. \b does not see "/" or "+" as part of a
// word, so short forms with them are written out.
func e(id string, k kind, rank int, code, pattern string) entry {
	return entry{id: id, kind: k, rank: rank, code: code, re: regexp.MustCompile(`\b(?:` + pattern + `)(?:\b|$)`)}
}

func ask(id string, k kind, rank int, hint, pattern string) entry {
	x := e(id, k, rank, "", pattern)
	x.hint = hint
	return x
}

const (
	breathing = `(?:breathing|resp(?:iratory|\.)? ?(?:effort)?)`
	severe    = `(?:sever(?:e|ely)|acute|mild|moderate|increas(?:ed|ing)|sudden|worsening|some|slight) `
)

var list = []entry{
	// Breathing
	e("short_of_breath", symptom, 80, "R06.02", `shortness of (?:breath|air)|short of (?:breath|air)|sob|soa|gasping(?: for (?:air|breath))?|can(?:'|no)?t breathe|unable to breathe|s\.o\.b\.?|dyspn(?:ea|eic|oea)|doe|can(?:'|no)?t (?:catch|get) (?:his|her|their|my) breath|(?:difficulty|trouble|hard time|problems?) (?:in )?breathing|diff(?:\.|iculty)? breathing|labou?red (?:breathing|resp\w*)|breathing (?:is |was )?labou?red|winded`),
	e("respiratory_distress", symptom, 85, "R06.03", `(?:resp(?:iratory|\.)?|breathing) distress`),
	e("wheezing", symptom, 60, "R06.2", `wheez(?:e|es|ing)`),
	e("low_oxygen", symptom, 70, "R09.02", `hypox(?:ia|ic|emia|emic)|desat(?:s|ted|ting|uration|urated|urating)?`),
	e("not_breathing", symptom, 95, "R09.2", `resp(?:iratory|\.)? arrest|not breathing|apne(?:a|ic)|agonal (?:resp\w*|breath\w*)`),
	e("cough", symptom, 25, "R05.9", `(?:productive |dry |congested )?cough(?:s|ing)?`),
	e("coughing_blood", symptom, 70, "R04.2", `hemoptysis|cough(?:ing|ed)? up blood`),
	e("stridor", symptom, 75, "R06.1", `strid(?:or|orous)`),
	e("hyperventilating", symptom, 50, "R06.4", `hyperventilat\w+`),
	e("copd_worse", illness, 82, "J44.1", `copd exac\w*|exac\w* (?:of |with )?(?:his |her )?copd|acute (?:on chronic )?copd`),
	e("copd", chronic, 30, "J44.9", `copd|emphysema|chronic obstructive (?:pulmonary|lung) disease`),
	e("asthma_worse", symptom, 81, "J45.901", `asthma (?:attack|exac\w*)|exac\w* of asthma`),
	e("asthma", chronic, 20, "J45.909", `asthma|asthmatic`),
	e("pneumonia", illness, 65, "J18.9", `pneumonia|pna`),
	e("respiratory_failure", illness, 88, "J96.90", `resp(?:iratory|\.)? failure`),
	e("lung_clot", illness, 85, "I26.99", `pulmonary embol(?:ism|us|i)`),
	e("lung_water", illness, 75, "J81.0", `(?:flash |acute )?pulmonary edema`),
	ask("choking", symptom, 85, "What was the patient choking on, and where was it?", `chok(?:ed|ing)|airway obstruct(?:ion|ed)|fbao|foreign body (?:in|airway)`),

	// Heart
	e("chest_pain", symptom, 90, "R07.9", `(?:sub-?sternal |left[- ]sided |central |crushing |sharp |dull |pleuritic |atypical |non-?radiating |radiating )*(?:chest|sternal) (?:pains?|pressure|tightness|discomfort|heaviness)|(?:pains?|pressure|tightness|discomfort|heaviness) (?:in|to|across|over|on) (?:the |his |her |their |my )?(?:mid |left |right |center of (?:the |his |her )?|middle of (?:the |his |her )?)?chest|cp|chest (?:hurts?|hurting|is tight)`),
	e("palpitations", symptom, 55, "R00.2", `palpitations?|(?:heart|chest) (?:is |was |started |began |has been |keeps? )?(?:racing|pounding|fluttering|skipping)`),
	e("fast_heart", symptom, 45, "R00.0", `(?:sinus )?tachy(?:cardi[ac]|cardic)?|rapid heart rate`),
	e("slow_heart", symptom, 55, "R00.1", `(?:sinus )?brady(?:cardi[ac]|cardic)?|slow heart rate`),
	e("afib", chronic, 55, "I48.91", `a[-. ]?fib(?:\.|rillation)?|atrial fib(?:rillation)?|af w(?:ith|/) ?rvr`),
	e("svt", illness, 80, "I47.10", `svt|supraventricular tachy\w*`),
	e("vtach", illness, 92, "I47.20", `v[- ]?tach|ventricular tachy\w*`),
	e("stemi", illness, 98, "I21.3", `stemi|st[- ]elevation (?:mi|myocardial infarction)`),
	e("nstemi", illness, 94, "I21.4", `n[- ]?stemi|non[- ]?st[- ]elevation (?:mi|myocardial infarction)`),
	e("heart_attack", illness, 92, "I21.9", `(?:acute )?(?:mi|ami)|heart attack|myocardial infarct(?:ion)?`),
	e("heart_failure", chronic, 45, "I50.9", `chf|(?:congestive )?heart failure`),
	e("angina", chronic, 40, "I20.9", `angina`),
	e("cardiac_arrest", symptom, 100, "I46.9", `cardiac arrest|full arrest|(?:cardio-?pulmonary|c/?p) arrest|(?:asystol(?:e|ic)|pulseless (?:and apneic)?|v[- ]?fib|ventricular fibrillation)`),
	e("low_pressure", symptom, 68, "I95.9", `hypotens(?:ion|ive)|low (?:blood pressure|bp|b/p)|(?:blood pressure|bp|b/p) (?:is |was |of |has been )?(?:very |too )?low`),
	e("high_pressure", chronic, 22, "I10", `htn|hypertens(?:ion|ive)|high (?:blood pressure|bp|b/p)`),
	e("fainting", symptom, 75, "R55", `syncop(?:e|al)|near[- ]?syncop(?:e|al)|pre-?syncop(?:e|al)|faint(?:ed|ing)?|passed out|passing out|black(?:ed|ing) out|syncopized`),

	// Brain and nerves
	e("altered_mental_status", symptom, 82, "R41.82", `altered (?:mental status|loc|level of consciousness|mentation)|ams|a\.?loc|(?:decreased|change in|diminished) (?:loc|mental status|level of consciousness|mentation)|altered`),
	e("confused", symptom, 65, "R41.0", `(?:increas(?:ed|ing) |acute |sudden |new |more )?(?:confus(?:ed|ion)|disorient(?:ed|ation))`),
	e("unconscious", symptom, 93, "R40.20", `unresponsive|unconscious(?:ness)?|comatose|obtunded|(?:found |was )?unarousable`),
	e("seizure", symptom, 88, "R56.9", `seiz(?:ure|ures|ing|ed)|sz|convulsions?|convulsing|post-?ictal|grand mal`),
	e("epilepsy", chronic, 35, "G40.909", `epilep(?:sy|tic)|seizure disorder|sz disorder`),
	e("stroke", illness, 93, "I63.9", `(?:acute |ischemic )?(?:stroke|cva)|cerebral infarct(?:ion)?`),
	e("tia", illness, 80, "G45.9", `tias?|transient ischemic attack|mini[- ]stroke`),
	e("facial_droop", symptom, 84, "R29.810", `(?:left |right |l |r )?(?:sided )?facial (?:droop(?:ing)?|weakness|asymmetry)|(?:face|mouth) (?:is |was )?droop(?:ing|ed|y)`),
	e("slurred_speech", symptom, 80, "R47.81", `slur(?:red|ring) (?:his |her |their )?(?:speech|words)|speech (?:is |was |to be )?(?:very |slightly )?slurred|slurred`),
	e("cannot_speak", symptom, 78, "R47.01", `aphasi[ac]|unable to speak|cannot speak`),
	e("dizzy", symptom, 50, "R42", `dizz(?:y|iness)|vertigo|light-?headed(?:ness)?`),
	e("weakness", symptom, 45, "R53.1", `(?:general(?:ized|ised)?|overall|increased|increasing|extreme|sudden|profound) (?:body )?weakness|weak(?:ness)?|asthenia`),
	e("tired", symptom, 30, "R53.83", `letharg(?:y|ic)|fatigued?|(?:very |more |unusually )(?:tired|sleepy|drowsy)`),
	e("headache", symptom, 45, "R51.9", `head-?aches?|h/a|migraines?`),
	e("numb", symptom, 48, "R20.0", `numb(?:ness)?`),
	e("tingling", symptom, 35, "R20.2", `tingling|paresthesias?|pins and needles`),
	e("paraplegia", chronic, 60, "G82.20", `paraplegi[ac]|paraplegic`),
	e("quadriplegia", chronic, 62, "G82.50", `(?:quadri|tetra)plegi[ac]`),
	ask("one_side_paralysis", chronic, 58, "Which side is paralyzed, and was it caused by an old stroke?", `hemi(?:plegi[ac]|paresis|paretic)`),
	e("dementia", chronic, 42, "F03.90", `dementia|demented`),
	e("alzheimers", chronic, 42, "G30.9", `alzheimer'?s?(?: disease)?`),
	e("parkinsons", chronic, 35, "G20.A1", `parkinson'?s?(?: disease)?`),
	e("ms", chronic, 40, "G35.D", `multiple sclerosis`),
	e("als_disease", chronic, 50, "G12.21", `lou gehrig\w*|amyotrophic lateral sclerosis`),
	e("cerebral_palsy", chronic, 40, "G80.9", `cerebral palsy`),

	// Stomach
	e("belly_rlq", symptom, 72, "R10.31", `(?:rlq|right lower quadrant)(?: abd\w*)?(?: pain| tenderness| discomfort)?`),
	e("belly_llq", symptom, 72, "R10.32", `(?:llq|left lower quadrant)(?: abd\w*)?(?: pain| tenderness| discomfort)?`),
	e("belly_ruq", symptom, 72, "R10.11", `(?:ruq|right upper quadrant)(?: abd\w*)?(?: pain| tenderness| discomfort)?`),
	e("belly_luq", symptom, 72, "R10.12", `(?:luq|left upper quadrant)(?: abd\w*)?(?: pain| tenderness| discomfort)?`),
	e("belly_top", symptom, 71, "R10.13", `epigastric (?:pain|discomfort|tenderness)`),
	e("belly_low", symptom, 70, "R10.30", `lower (?:abd(?:omen|ominal|\.)?|stomach|belly) (?:pains?|cramp\w*|discomfort)`),
	e("belly_all", symptom, 70, "R10.84", `(?:general(?:ized)?|diffuse) (?:abd(?:omen|ominal|\.)?|stomach|belly) (?:pains?|cramp\w*|discomfort|tenderness)`),
	e("belly_pain", symptom, 68, "R10.9", `(?:abd(?:omen|ominal|\.)?|stomach|belly|tummy) (?:pains?|cramp\w*|discomfort|aches?|hurts?)|stomach-?aches?|pains? (?:in|to|across) (?:the |his |her |their )?(?:abd(?:omen|\.)?|stomach|belly)|abd\.? pain`),
	e("nausea_and_vomiting", symptom, 52, "R11.2", `n/v(?:/d)?|n&v|nausea (?:and|with|&|w/) ?vomit\w*|nauseated and vomiting|vomiting and nausea`),
	e("nausea", symptom, 35, "R11.0", `nause(?:a|ated|ous)|queasy`),
	e("vomiting", symptom, 50, "R11.10", `vomit(?:ing|ed|s)?|emesis|throwing up|threw up|emetic episode\w*`),
	e("diarrhea", symptom, 40, "R19.7", `diarrh?o?ea|loose stools?`),
	e("constipation", symptom, 35, "K59.00", `constipat(?:ed|ion)`),
	e("vomiting_blood", symptom, 82, "K92.0", `hematemesis|vomit(?:ing|ed)? (?:up )?blood|coffee[- ]ground (?:emesis|vomit\w*)`),
	e("black_stool", symptom, 74, "K92.1", `melena|(?:dark |black )?tarry stools?|black stools?`),
	e("gi_bleed", symptom, 80, "K92.2", `g\.?i\.? bleed(?:ing)?|gib|gastrointestinal (?:bleed\w*|hemorrhage)`),
	e("rectal_bleeding", symptom, 72, "K62.5", `rectal bleed(?:ing)?|bleeding from (?:the |his |her )?rectum|brbpr`),
	e("bowel_blockage", illness, 74, "K56.609", `(?:small )?bowel obstruction|sbo`),
	e("dehydrated", symptom, 48, "E86.0", `dehydrat(?:ed|ion)`),
	e("cannot_swallow", symptom, 40, "R13.10", `dysphagia|(?:difficulty|trouble) swallowing`),
	e("feeding_tube", status, 25, "Z93.1", `(?:peg|g)[- ]tubes?|gastrostomy`),

	// Kidneys and bladder
	e("esrd", chronic, 58, "N18.6", `esrd|end[- ]stage (?:renal|kidney) (?:disease|failure)|esrf|end[- ]stage renal`),
	e("dialysis", status, 57, "Z99.2", `(?:hemo-?)?dialysis|\bhd\b (?:tx|treatment|chair)`),
	e("acute_kidney", illness, 60, "N17.9", `aki|acute (?:kidney (?:injury|failure)|renal failure)`),
	e("uti", illness, 45, "N39.0", `utis?|urinary tract infection`),
	e("blood_in_urine", symptom, 48, "R31.9", `hematuria|blood in (?:the |his |her )?urine`),
	e("cannot_urinate", symptom, 48, "R33.9", `urinary retention|unable to (?:urinate|void)`),
	e("vaginal_bleeding", symptom, 70, "N93.9", `vaginal bleed(?:ing)?`),
	ask("pregnancy", symptom, 86, "How far along is she, and what was the problem? Pregnancy codes need the week.", `pregnan(?:t|cy)|contractions|in labor|water broke|weeks gestation|wks gest\w*|crowning|gravida`),

	// Sugar and body chemistry
	e("low_sugar", symptom, 84, "E16.2", `hypoglyc(?:emi[ac]|aemi[ac])|low (?:blood )?sugar|low blood glucose|low bgl?|(?:blood sugar|bgl?|glucose) (?:is |was |reading )?low`),
	e("high_sugar", symptom, 58, "R73.9", `hyperglyc(?:emi[ac]|aemi[ac])|high (?:blood )?sugar|high blood glucose|(?:blood sugar|bgl?|glucose) (?:is |was |reading )?(?:high|elevated)|elevated (?:blood sugar|bgl?|glucose)`),
	e("dka", illness, 84, "E11.10", `dka|diabetic ketoacidosis`),
	e("diabetes", chronic, 20, "E11.9", `diabet(?:es|ic)(?: mellitus)?|t2dm|niddm|iddm|dm(?: ?(?:2|ii|type 2))?`),

	// Infection
	e("fever", symptom, 46, "R50.9", `fever(?:ish|s)?|febrile|pyrexia`),
	e("chills", symptom, 25, "R68.83", `chills|rigors`),
	e("sepsis", illness, 90, "A41.9", `sep(?:sis|tic)(?: shock)?|urosepsis`),
	e("covid", illness, 55, "U07.1", `covid(?:-?19)?|sars-?cov-?2|coronavirus`),
	e("flu", illness, 45, "J11.1", `influenza|the flu`),
	e("cellulitis", illness, 46, "L03.90", `cellulitis`),

	e("rash", symptom, 40, "R21", `(?:itchy |red |raised )*rash(?:es)?`),
	e("hiccups", symptom, 30, "R06.6", `hic(?:c|k)ups?|singultus`),
	e("heart_block", illness, 86, "I44.2", `(?:third|3rd)[- ]degree (?:heart |av )?block|complete heart block`),
	e("falls_often", symptom, 38, "R29.6", `(?:repeated|frequent|multiple|several|recurrent) falls|fall(?:en|s|ing) (?:\d+|two|three|four|several|multiple) times`),

	// Behavior and substances
	e("suicidal", symptom, 86, "R45.851", `suicidal(?: ideations?| thoughts?)?|(?:thoughts of |wants? to |wanting to |threaten(?:ed|ing) to )(?:killing|kill|harming|harm|hurting|hurt) (?:himself|herself|themselves|self)`),
	e("homicidal", symptom, 86, "R45.850", `homicidal(?: ideations?| thoughts?)?`),
	e("anxious", symptom, 40, "F41.9", `anxi(?:ety|ous)(?: attack)?|panic attack`),
	e("agitated", symptom, 58, "R45.1", `agitat(?:ed|ion)|restless(?:ness)?`),
	e("violent", symptom, 62, "R45.6", `combative|violent|physically aggressive|assaultive`),
	e("hallucinating", symptom, 66, "R44.3", `hallucinat(?:ing|ions?)|(?:hearing|seeing) (?:voices|things)`),
	e("psychosis", illness, 64, "F29", `psychosis|psychotic`),
	e("schizophrenia", chronic, 40, "F20.9", `schizophreni[ac]`),
	e("bipolar", chronic, 35, "F31.9", `bipolar`),
	e("depressed", chronic, 28, "F32.A", `depress(?:ed|ion)`),
	e("drunk", symptom, 55, "F10.929", `etoh intox\w*|(?:alcohol|heavily|highly|acutely) intoxicat(?:ed|ion)|intoxicat(?:ed|ion)|drunk|inebriated`),
	ask("overdose", symptom, 91, "What was taken, and was it on purpose? The code depends on both.", `overdos(?:e|ed|ing)|od(?:'?ed|'d)?|got into (?:\w+ ){0,3}?(?:pills?|meds?|medications?)|accidental ingestion|(?:took|ingested|swallowed) (?:a |the )?(?:bottle|handful|\d+) (?:of )?(?:pills?|tablets?)`),

	// Injury and the outside world
	e("head_injury", symptom, 74, "S09.90XA", `(?:closed )?head (?:injur(?:y|ies)|trauma)|(?:hit|struck|bumped) (?:his|her|the|their) head|chi\b`),
	e("bleeding", symptom, 60, "R58", `hemorrhag(?:e|ing)|(?:active |uncontrolled |severe |heavy )bleeding`),
	e("nosebleed", symptom, 50, "R04.0", `epistaxis|nose-? ?bleed(?:ing|s)?`),
	e("anaphylaxis", symptom, 92, "T78.2XXA", `anaphyla(?:xis|ctic)(?: shock| reaction)?`),
	e("allergic_reaction", symptom, 70, "T78.40XA", `allergic reaction`),
	e("hives", symptom, 45, "L50.9", `hives|urticaria`),
	ask("burn", symptom, 82, "Where is the burn, how deep, and what caused it?", `burn(?:s|ed)(?: to| on)|(?:1st|2nd|3rd|first|second|third|partial|full)[- ](?:degree|thickness) burns?`),
	e("heat_stroke", symptom, 90, "T67.01XA", `heat[- ]?stroke`),
	e("heat_exhaustion", symptom, 68, "T67.5XXA", `heat exhaustion|overheated`),
	e("hypothermia", symptom, 78, "T68.XXXA", `hypothermi[ac]`),
	e("electric_shock", symptom, 85, "T75.4XXA", `electrocut(?:ed|ion)|electric(?:al)? shock`),
	e("near_drowning", symptom, 92, "T75.1XXA", `drown(?:ing|ed)|submersion`),
	ask("wound_gun_knife", symptom, 96, "Where is the wound, and how did it happen?", `gsw|gun-?shot(?: wounds?)?|stab(?:bed|bing)?(?: wounds?)?|penetrating (?:trauma|wound|injury)`),
	e("fall", cause, 40, "W19.XXXA", `glf|ground[- ]level fall|mechanical fall|slipped(?: and fell)?|tripped(?: and fell| over)?|fell|(?:had |suffered |sustained |a |s/p |after a |from a )fall|falls`),
	e("car_crash", cause, 50, "V89.2XXA", `mv[ac]|motor vehicle (?:collision|crash|accident)|car (?:accident|crash|wreck)|t-?boned|rear[- ]ended|rollover`),
	e("assault", cause, 45, "Y09", `assault(?:ed)?|(?:was |been )(?:punched|beaten|jumped)`),

	// How the patient lives
	e("bed_confined", status, 56, "Z74.01", `bed[- ]?(?:bound|confined|ridden|fast)|confined to (?:a |his |her |the )?bed`),
	e("wheelchair", status, 20, "Z99.3", `wheel-?chair[- ](?:bound|dependent)`),
	e("oxygen_dependent", status, 38, "Z99.81", `(?:home o2|home oxygen|(?:o2|oxygen)[- ]depend(?:ent|ence|ant)|chronic(?:ally on)? (?:o2|oxygen)|continuous home (?:o2|oxygen))`),
	e("ventilator", status, 66, "Z99.11", `(?:vent(?:ilator)?)[- ]depend(?:ent|ence|ant)|on (?:a |the |home )?(?:vent|ventilator)|chronic (?:vent|ventilator)`),
	e("trach", status, 40, "Z93.0", `trach(?:eostomy)?(?: tube)?`),
	e("colostomy", status, 15, "Z93.3", `colostomy`),
	e("hospice", status, 40, "Z51.5", `hospice|comfort care|palliative`),
	e("contractures", chronic, 45, "M24.50", `contractures?|contracted (?:legs?|arms?|extremit\w+|limbs?|lower|upper)`),
	e("obese", chronic, 38, "E66.01", `morbid(?:ly)? obes(?:e|ity)|bariatric`),
	e("muscle_weakness", chronic, 44, "M62.81", `(?:generalized )?muscle weakness`),
	e("debility", symptom, 40, "R53.81", `debilit(?:y|ated)|decondition(?:ed|ing)|general(?:ized)? decline|malaise`),
	e("failure_to_thrive", symptom, 42, "R62.7", `failure to thrive|ftt`),
	e("fever_unknown_pain", symptom, 10, "R52", `(?:general(?:ized)?|all over|total) (?:body )?(?:pain|aches?)|body aches|hurts all over`),

	// Why an ambulance
	e("cannot_walk", necessity, 0, "", `(?:unable|not able|inability) to (?:walk|ambulate|bear (?:any )?weight|stand)|non-?ambulatory|(?:can ?not|can't|could ?n[o']t|cannot|could not) (?:walk|ambulate|stand|bear (?:any )?weight)|non[- ]weight[- ]bearing|nwb|does not (?:walk|ambulate)|no longer (?:walks?|ambulat\w+)`),
	e("walked", necessity, 0, "", `ambulatory(?: on scene| at scene| upon arrival| to)?|(?:walk(?:ed|s|ing)|ambulat(?:ed|es|ing)) (?:to|with|w/|out|on|around|over|without|w/o)|(?:able|was able) to (?:walk|ambulate)|stood (?:and|up|with)|stand(?:s|ing)? and pivot\w*|steady gait`),
	e("cannot_sit", necessity, 0, "", `(?:unable|not able|inability) to (?:safely )?(?:sit(?: up| upright)?|maintain (?:an? )?(?:upright |sitting |seated )(?:position|posture)|tolerate (?:a )?(?:sitting|wheel-?chair|upright)\w*)|(?:can ?not|can't|could not|couldn't) (?:safely )?(?:sit(?: up| upright)?|tolerate sitting|hold (?:himself|herself) up)|poor (?:trunk|sitting) (?:control|balance)`),
	e("cannot_get_up", necessity, 0, "", `(?:unable|not able|inability) to (?:get (?:up|out of bed)|transfer|reposition)(?: self| himself| herself| without (?:help|assist\w*))?|(?:max(?:imum|imal)?|total|full|2|two)[- ](?:person )?assist|(?:can ?not|can't|could not) (?:get (?:up|out of bed)|transfer)|total care|hoyer(?: lift)?|dependent (?:for|on staff for) (?:all )?(?:transfers|adls)`),
	e("sheet_moved", necessity, 0, "", `(?:draw ?sheet|sheet)[- ](?:lift(?:ed)?|slide|transfer\w*|drag|pull\w*)|(?:via|by|using|with) (?:a |the )?(?:\d|two|three|four)?[- ]?(?:person |man )?(?:draw ?sheet|sheet|slide ?board|mega ?mover)|x ?\d? ?sheet`),
	e("restrained", necessity, 0, "", `(?:soft|physical(?:ly)?|four[- ]point|4[- ]point|wrist) restrain(?:t|ts|ed)|restrain(?:ed|ts)(?: applied| used| for)?`),
	e("needs_oxygen", necessity, 0, "", `(?:requir\w+|needs?|needing|on|placed on|given|administered|started on|received|via) (?:continuous |supplemental |high[- ]flow |\d+(?:\.\d)? ?(?:l|lpm|liters?)(?: of)? ?)*(?:o2|oxygen)|(?:o2|oxygen) (?:@|at|via|by) ?\d* ?|\d+(?:\.\d)? ?(?:lpm|liters?|l/min)(?: ?(?:via|by|of|on|nc|nrb|n/c)\b)?|nrb|non-?rebreather|cpap|bipap`),
	e("needs_monitor", necessity, 0, "", `(?:cardiac|heart|ekg|ecg) monitor(?:ing|ed)?|(?:12|4|3)[- ]lead`),
	e("isolation", necessity, 0, "", `(?:contact|droplet|airborne|isolation|enteric) (?:isolation|precautions?)|mrsa|c[- ]?diff|vre`),
	e("spine_held", necessity, 0, "", `c[- ]?collar|cervical collar|back-?board(?:ed)?|spinal (?:motion restriction|immobiliz\w+|precautions)|smr`),
	e("suction", necessity, 0, "", `suction(?:ed|ing)?`),
}

// ---- parts of the body ----

// part is a place that can hurt or be hurt. Codes come as right, left, side not
// given; a part with one code has no side.
type part struct {
	id, re       string
	pain, injury []string
	fracture     []string
	cut          []string
}

func one(c string) []string { return []string{c} }
func sides(r, l, u string) []string {
	return []string{r, l, u}
}

var parts = []part{
	{"lower_back", `(?:mid to )?low(?:er)? back|lumbar(?: spine)?|l-?spine|tail ?bone|coccyx|sacr(?:um|al)`, one("M54.50"), one("S39.92XA"), one("S32.009A"), nil},
	{"upper_back", `(?:upper|mid(?:dle)?) back|thoracic(?: spine)?|t-?spine|between (?:his|her|the) shoulder blades`, one("M54.6"), one("S29.9XXA"), one("S22.009A"), nil},
	{"back", `back|spine|spinal`, one("M54.9"), one("S39.92XA"), nil, nil},
	{"neck", `neck|c-?spine|cervical(?: spine)?`, one("M54.2"), one("S19.9XXA"), one("S12.9XXA"), nil},
	{"throat", `throat`, one("R07.0"), one("S19.9XXA"), nil, nil},
	{"face", `face|facial|cheek|chin|nose|forehead|eye ?brow|lips?|mouth`, one("R51.9"), one("S09.93XA"), one("S02.92XA"), one("S01.81XA")},
	{"jaw", `jaw`, one("R68.84"), one("S09.93XA"), one("S02.609A"), one("S01.81XA")},
	{"eye", `eyes?(?:ball)?`, sides("H57.11", "H57.12", "H57.10"), sides("S05.91XA", "S05.92XA", "S05.90XA"), nil, nil},
	{"scalp", `scalp|back of (?:the |his |her )?head`, one("R51.9"), one("S09.90XA"), one("S02.91XA"), one("S01.01XA")},
	{"head", `head|skull|temple|occipital`, one("R51.9"), one("S09.90XA"), one("S02.91XA"), one("S01.91XA")},
	{"ribs", `ribs?(?: cage)?`, one("R07.81"), one("S29.9XXA"), sides("S22.31XA", "S22.32XA", "S22.39XA"), nil},
	{"flank", `flank`, sides("R10.A1", "R10.A2", "R10.A0"), one("S39.91XA"), nil, nil},
	{"pelvis", `pelvi(?:s|c)`, sides("R10.21", "R10.22", "R10.20"), one("S39.93XA"), one("S32.9XXA"), nil},
	{"groin", `groin`, sides("R10.31", "R10.32", "R10.30"), one("S39.91XA"), nil, nil},
	{"hip", `hips?`, sides("M25.551", "M25.552", "M25.559"), sides("S79.911A", "S79.912A", "S79.919A"), sides("S72.001A", "S72.002A", "S72.009A"), nil},
	{"knee", `knees?`, sides("M25.561", "M25.562", "M25.569"), sides("S89.91XA", "S89.92XA", "S89.90XA"), nil, sides("S81.011A", "S81.012A", "S81.019A")},
	{"ankle", `ankles?|(?:lateral |medial )?malleol(?:us|i|ar)`, sides("M25.571", "M25.572", "M25.579"), sides("S99.911A", "S99.912A", "S99.919A"), sides("S82.891A", "S82.892A", "S82.899A"), nil},
	{"toe", `(?:big |great )?toes?`, sides("M79.674", "M79.675", "M79.676"), sides("S99.921A", "S99.922A", "S99.929A"), nil, nil},
	{"foot", `foot|feet|heels?`, sides("M79.671", "M79.672", "M79.673"), sides("S99.921A", "S99.922A", "S99.929A"), sides("S92.901A", "S92.902A", "S92.909A"), sides("S91.311A", "S91.312A", "S91.319A")},
	{"thigh", `thighs?|femur|upper leg|hamstring`, sides("M79.651", "M79.652", "M79.659"), sides("S79.921A", "S79.922A", "S79.929A"), sides("S72.91XA", "S72.92XA", "S72.90XA"), sides("S71.111A", "S71.112A", "S71.119A")},
	{"lower_leg", `lower leg|shins?|cal(?:f|ves)|tibia|fibula|tib[-/ ]?fib`, sides("M79.661", "M79.662", "M79.669"), sides("S89.91XA", "S89.92XA", "S89.90XA"), sides("S82.201A", "S82.202A", "S82.209A"), sides("S81.811A", "S81.812A", "S81.819A")},
	{"leg", `legs?|lower extremit(?:y|ies)|r?l?le\b`, sides("M79.604", "M79.605", "M79.606"), sides("S89.91XA", "S89.92XA", "S89.90XA"), nil, sides("S81.811A", "S81.812A", "S81.819A")},
	{"shoulder", `shoulders?`, sides("M25.511", "M25.512", "M25.519"), sides("S49.91XA", "S49.92XA", "S49.90XA"), sides("S42.91XA", "S42.92XA", "S42.90XA"), nil},
	{"collarbone", `clavicle|collar-? ?bone`, sides("M25.511", "M25.512", "M25.519"), sides("S49.91XA", "S49.92XA", "S49.90XA"), sides("S42.001A", "S42.002A", "S42.009A"), nil},
	{"elbow", `elbows?`, sides("M25.521", "M25.522", "M25.529"), sides("S59.901A", "S59.902A", "S59.909A"), nil, sides("S51.011A", "S51.012A", "S51.019A")},
	{"forearm", `fore-?arms?|radius|ulna`, sides("M79.631", "M79.632", "M79.639"), sides("S59.911A", "S59.912A", "S59.919A"), sides("S52.91XA", "S52.92XA", "S52.90XA"), sides("S51.811A", "S51.812A", "S51.819A")},
	{"wrist", `wrists?`, sides("M25.531", "M25.532", "M25.539"), sides("S69.91XA", "S69.92XA", "S69.90XA"), sides("S62.101A", "S62.102A", "S62.109A"), sides("S61.511A", "S61.512A", "S61.519A")},
	{"finger", `fingers?|thumbs?`, sides("M79.644", "M79.645", "M79.646"), sides("S69.91XA", "S69.92XA", "S69.90XA"), nil, one("S61.219A")},
	{"hand", `hands?|palm`, sides("M79.641", "M79.642", "M79.643"), sides("S69.91XA", "S69.92XA", "S69.90XA"), sides("S62.91XA", "S62.92XA", "S62.90XA"), sides("S61.411A", "S61.412A", "S61.419A")},
	{"upper_arm", `upper arms?|humerus|biceps?`, sides("M79.621", "M79.622", "M79.629"), sides("S49.91XA", "S49.92XA", "S49.90XA"), sides("S42.301A", "S42.302A", "S42.309A"), sides("S41.111A", "S41.112A", "S41.119A")},
	{"arm", `arms?|upper extremit(?:y|ies)|r?l?ue\b`, sides("M79.601", "M79.602", "M79.603"), sides("S49.91XA", "S49.92XA", "S49.90XA"), nil, sides("S41.111A", "S41.112A", "S41.119A")},
	{"chest_wall", `chest(?: wall)?|sternum`, one("R07.9"), one("S29.9XXA"), one("S22.20XA"), nil},
	{"abdomen", `abd(?:omen|ominal|\.)?|stomach|belly`, one("R10.9"), one("S39.91XA"), nil, nil},
}

const (
	sideRE = `(?:\b(right|left|bilateral|both|rt|lt|r|l|\(r\)|\(l\))\b\.?(?:[- ]sided)? ?)?`
	hurtRE = `(?:pains?|painful|hurts?|hurting|aches?|aching|sore(?:ness)?|discomfort|tender(?:ness)?|cramp(?:s|ing)?|spasms?|ttp)`
	// Words that say something is hurt, not only that it hurts.
	injuryRE = `(?:injur(?:y|ies|ed)|deform(?:ity|ed|ities)|swelling|swollen|bruis(?:e|es|ing|ed)|contusions?|hematoma|ecchymosis|abrasions?|crepitus|shorten(?:ed|ing)(?: and (?:externally |internally )?rotat(?:ed|ion))?|(?:externally |internally )rotated|dislocat(?:ed|ion)|sprain(?:ed)?|trauma|goose egg)`
	brokenRE = `(?:fractur(?:e|ed|es)|fx'?s?|broken?)`
	cutRE    = `(?:lac(?:eration|erations|s|\.)?|cuts?|gash|avulsion|skin tears?|open wounds?)`
)

type bodyRule struct {
	p    *part
	what string // pain, injury, fracture, cut
	re   *regexp.Regexp
	side int // which group holds the side
}

var body []bodyRule

// A sentence with none of the words for pain or harm needs no closer look, and
// neither does a part of the body it does not name.
var harmed = regexp.MustCompile(`\b(?:` + hurtRE + `|` + injuryRE + `|` + brokenRE + `|` + cutRE + `)|twist|roll|turn|wrench|smash|crush|jam|mangle|fell|fall|land|came down|struck|hit|bang|lacerat|slic|gash|\bred\b`)
var named = map[*part]*regexp.Regexp{}

func init() {
	for i := range parts {
		p := &parts[i]
		named[p] = regexp.MustCompile(`\b(?:` + p.re + `)`)
		for _, w := range []struct {
			name, words string
			codes       []string
		}{{"fracture", brokenRE, p.fracture}, {"cut", cutRE, p.cut}, {"injury", injuryRE, p.injury}, {"pain", hurtRE, p.pain}} {
			if w.codes == nil {
				continue
			}
			add := func(pattern string, side int) {
				body = append(body, bodyRule{p, w.name, regexp.MustCompile(pattern), side})
			}
			of := `(?:(?:in|to|of|on|at|over|near|around|across|along|from|under|above|below|behind|inside) )?`
			// "left hip pain", "right distal wrist is swollen"
			add(sideRE+`\b(?:proximal |distal |lateral |medial |anterior |posterior |inner |outer |upper |lower )*(?:`+p.re+`)\b(?: (?:area|joint|region|bone))?,?(?: (?:is|was|are|were|has|had|with|appears?|to be|visibly|obviously|very|severe(?:ly)?|noted|slightly|constant|sharp|dull|traumatic|acute|chronic))* ?`+w.words+`\b`, 1)
			// "pain in the left hip", "obvious deformity noted to R wrist"
			add(`\b`+w.words+`(?: (?:is |was )?(?:noted|found|present|observed|located|visible|radiating|increasing|worse|mostly|only))* `+of+`(?:(?:bottom|top|side|front|tip) of )?(?:the |his |her |their |pt'?s |patient'?s |both )?`+sideRE+`(?:the |his |her )?(?:proximal |distal |lateral |medial |anterior |posterior |inner |outer |(?:side|bottom|top|front|back|base|tip) of (?:the |his |her )?)*(?:`+p.re+`)\b`, 1)
			if w.name == "cut" { // "cut left lower leg on a metal edge"
				add(`\b(?:cut|lacerated|sliced|gashed) (?:his |her |their |the )?`+sideRE+`(?:`+p.re+`)\b`, 1)
			}
			if w.name == "injury" { // "twisted her left ankle", "landed on his right hip"
				add(`\b(?:(?:red|swollen|deformed|injured|bruised|mangled|crushed)(?:,? and |, | ))+`+sideRE+`(?:`+p.re+`)\b`, 1) // "swollen R lower leg"
				add(`\b(?:injured|hurt|twisted|rolled|turned|sprained|wrenched|smashed|crushed|jammed|(?:fell|falling|landed|landing|came down)(?: \w+){0,4}? on(?:to)?|struck|hit|banged) (?:his |her |their |the )?`+sideRE+`(?:`+p.re+`)\b`, 1)
			}
		}
	}
}

func (r *bodyRule) code(side string) string {
	codes := map[string][]string{"pain": r.p.pain, "injury": r.p.injury, "fracture": r.p.fracture, "cut": r.p.cut}[r.what]
	if len(codes) == 1 {
		return codes[0]
	}
	switch side {
	case "right":
		return codes[0]
	case "left":
		return codes[1]
	}
	return codes[2]
}

func (r *bodyRule) name() string { return fmt.Sprintf("%s_%s", r.p.id, r.what) }

// ---- pressure ulcers ----

var (
	ulcerRE = regexp.MustCompile(`\b(?:pressure (?:ulcers?|sores?|injur(?:y|ies)|wounds?)|decub(?:itus|iti|s)?(?: ulcers?)?|bed ?sores?)\b`)
	stageRE = regexp.MustCompile(`\b(?:stage|stg|st)\.? ?(1|2|3|4|iv|iii|ii|i|one|two|three|four)\b|\b(unstageable)\b`)
	siteRE  = regexp.MustCompile(sideRE + `\b(sacr(?:um|al)|coccyx|coccygeal|tail ?bone|buttocks?|heels?|hips?|ankles?|elbows?|upper back|lower back)\b`)
)

// ulcerCode builds the code from place, side and stage; each has its own letter.
func ulcerCode(site, side, stage string) string {
	s := map[string]string{"1": "1", "i": "1", "one": "1", "2": "2", "ii": "2", "two": "2", "3": "3", "iii": "3", "three": "3", "4": "4", "iv": "4", "four": "4", "unstageable": "0"}[stage]
	if s == "" {
		s = "9"
	}
	n := map[string]string{"right": "1", "left": "2"}[side]
	if n == "" {
		n = "0"
	}
	switch {
	case strings.HasPrefix(site, "sac"), strings.HasPrefix(site, "coc"), strings.HasPrefix(site, "tail"):
		return "L89.15" + s
	case strings.HasPrefix(site, "butt"):
		return "L89.3" + n + s
	case strings.HasPrefix(site, "heel"):
		return "L89.6" + n + s
	case strings.HasPrefix(site, "hip"):
		return "L89.2" + n + s
	case strings.HasPrefix(site, "ank"):
		return "L89.5" + n + s
	case strings.HasPrefix(site, "elb"):
		return "L89.0" + n + s
	}
	if s == "9" {
		return "L89.90"
	}
	return "L89.9" + map[string]string{"0": "5", "1": "1", "2": "2", "3": "3", "4": "4"}[s]
}

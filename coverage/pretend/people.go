package pretend

// People are the made-up members of the sample payers in testdata/setup.json.
func People() []Policy {
	const jan = "2026-01-01"
	mcr := func(last, first, birth, number string, lines ...string) Policy {
		return Policy{Payer: "CMS", Last: last, First: first, Birth: birth, Sex: "F", Number: number, From: "2018-01-01", Lines: lines}
	}
	return []Policy{
		mcr("PICKERING", "DALE", "1944-07-15", "0EG4TE5MK71"),
		mcr("QUILLEN", "PEARL", "1941-03-02", "0EG4TE5MK72", "EB*R***QM*TX QMB Plan", "DTP*290*D8*20250401"),
		{Payer: "MCD01", Last: "QUILLEN", First: "PEARL", Birth: "1941-03-02", Sex: "F", Number: "501000001", From: jan, Bare: true, Lines: []string{"EB*1**30*QM", "DTP*291*D8*20260101"}},
		mcr("RAVENEL", "OTIS", "1939-11-20", "0EG4TE5MK73", "EB*U**30*HN", "REF*18*H1234", "REF*N6*001*GULFSTAR GOLD", "DTP*290*D8*20260101", "MSG*MA Bill Option Code- C", "LS*2120", "NM1*PRP*2*GULFSTAR", "LE*2120"),
		{Payer: "ADV01", Last: "RAVENEL", First: "OTIS", Birth: "1939-11-20", Sex: "M", Number: "GA7781", From: jan},
		mcr("STOCKARD", "NELL", "1950-05-05", "0EG4TE5MK74", "EB*R**30*12", "REF*IG*GRP77", "DTP*290*D8*20200101", "LS*2120", "NM1*PRP*2*MERIDIAN HEALTH PLAN", "LE*2120"),
		{Payer: "COM01", Last: "STOCKARD", First: "NELL", Birth: "1950-05-05", Sex: "F", Number: "MH5510", From: jan},
		mcr("TILLERY", "HAL", "1945-08-08", "0EG4TE5MK75", "EB*R**30*47", "REF*IG*CLAIM9", "REF*6P*DOL 01072026", "DTP*290*D8*20260107", "MSG*ORM - Y", "LS*2120", "NM1*PRP*2*SAMPLE LIABILITY CO", "LE*2120"),
		{Payer: "COM01", Last: "MARLOWE", First: "KIT", Birth: "2015-06-06", Sex: "M", Number: "MH9001", From: jan, Insured: []string{"MARLOWE", "ADA"}},
		{Payer: "COM01", Last: "NETTLES", First: "INEZ", Birth: "1980-02-02", Sex: "F", Number: "MH7002", From: "2025-01-01", To: "2026-06-30"},
		{Payer: "MCD01", Last: "KETTLE", First: "JUDE", Birth: "1990-09-09", Sex: "M", Number: "502000002", From: jan},
		mcr("IRONS", "ENID", "1940-01-10", "0EG4TE5MK76", "EB*X**45*MA**26", "DTP*292*D8*20261001", "MSG*Revocation Code - 0"),
		{Payer: "CMS", Last: "LARKSPUR", First: "GWEN", Birth: "1946-04-04", Sex: "F", Number: "0EG4TE5MK77", Bare: true, Lines: []string{"EB*1**30*MA", "DTP*291*D8*20110401"}},
	}
}

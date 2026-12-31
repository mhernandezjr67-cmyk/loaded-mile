package edi

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
)

// Wrap puts a PDF into an HL7 Unstructured Document (C-CDA R2.1). The document says that this program made it from the
// agency's records. It names no signer, because nobody signs it here.
// Whose number the member number is, is not known in HL7's own register, so it goes without one (UNK).
func Wrap(a *Attachment, x Paper) ([]byte, error) {
	if x.Code == "" || x.Title == "" || len(x.Date) != 10 {
		return nil, errors.New("a paper needs a title, a date and a LOINC code to go into an HL7 document")
	}
	e := func(s string) string {
		var b bytes.Buffer
		xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	sex := `<administrativeGenderCode nullFlavor="UNK"/>`
	if n := map[string]string{"M": "Male", "F": "Female"}[a.Patient.Sex]; n != "" {
		sex = fmt.Sprintf(`<administrativeGenderCode code="%s" codeSystem="2.16.840.1.113883.5.1" displayName="%s"/>`, a.Patient.Sex, n)
	}
	born := `<birthTime nullFlavor="UNK"/>`
	if len(a.Patient.Born) == 10 {
		born = `<birthTime value="` + e(compact(a.Patient.Born)) + `"/>`
	}
	middle := ""
	if a.Patient.Middle != "" {
		middle = "<given>" + e(a.Patient.Middle) + "</given>"
	}
	at := a.At.Format("20060102150405-0700")
	p := a.Provider
	npi := `<id root="2.16.840.1.113883.4.6" extension="` + e(p.NPI) + `"/>`
	phone := `<telecom nullFlavor="UNK"/>`
	if d := digits(p.Phone); len(d) == 10 {
		phone = `<telecom use="WP" value="tel:+1-` + d[:3] + "-" + d[3:6] + "-" + d[6:] + `"/>`
	}
	addr := `<addr use="WP"><streetAddressLine>` + e(p.Street) + `</streetAddressLine><city>` + e(p.City) + `</city><state>` + e(p.State) + `</state><postalCode>` + e(p.ZIP) + `</postalCode><country>US</country></addr>`
	var b strings.Builder
	fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?>
<ClinicalDocument xmlns="urn:hl7-org:v3" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
<realmCode code="US"/>
<typeId root="2.16.840.1.113883.1.3" extension="POCD_HD000040"/>
<templateId root="2.16.840.1.113883.10.20.22.1.1" extension="2015-08-01"/>
<templateId root="2.16.840.1.113883.10.20.22.1.10" extension="2015-08-01"/>
<id root="%s"/>
<code code="%s" codeSystem="2.16.840.1.113883.6.1" codeSystemName="LOINC" displayName="%s"/>
<title>%s</title>
<effectiveTime value="%s"/>
<confidentialityCode code="N" codeSystem="2.16.840.1.113883.5.25"/>
<languageCode code="en-US"/>
<recordTarget><patientRole><id nullFlavor="UNK" extension="%s"/><addr nullFlavor="UNK"/><telecom nullFlavor="UNK"/>
<patient><name><given>%s</given>%s<family>%s</family></name>%s%s<raceCode nullFlavor="UNK"/><ethnicGroupCode nullFlavor="UNK"/></patient></patientRole></recordTarget>
`, uuid(a, x), e(x.Code), e(x.Name), e(x.Title), at, e(a.Patient.MemberID), e(a.Patient.First), middle, e(a.Patient.Last), sex, born)
	fmt.Fprintf(&b, `<author><time value="%s"/><assignedAuthor>%s%s%s<assignedAuthoringDevice><manufacturerModelName>Loaded Mile</manufacturerModelName><softwareName>Loaded Mile packets</softwareName></assignedAuthoringDevice><representedOrganization>%s<name>%s</name>%s%s</representedOrganization></assignedAuthor></author>
<custodian><assignedCustodian><representedCustodianOrganization>%s<name>%s</name>%s%s</representedCustodianOrganization></assignedCustodian></custodian>
<documentationOf><serviceEvent classCode="PCPR"><effectiveTime><low value="%s"/><high value="%s"/></effectiveTime></serviceEvent></documentationOf>
<component><nonXMLBody><text mediaType="application/pdf" representation="B64">%s</text></nonXMLBody></component>
</ClinicalDocument>
`, at, npi, addr, phone, npi, e(p.Name), phone, addr, npi, e(p.Name), phone, addr, compact(a.From), compact(a.To), base64.StdEncoding.EncodeToString(x.PDF))
	return []byte(b.String()), nil
}

// uuid names a document by what is in it, so the same paper in the same file always has the same name.
func uuid(a *Attachment, x Paper) string {
	s := sha256.Sum256(append([]byte(a.ID+"\x00"+x.Title+"\x00"+x.Date+"\x00"), x.PDF...))
	s[6], s[8] = s[6]&0x0f|0x80, s[8]&0x3f|0x80 // version 8: made in our own way
	return strings.ToUpper(fmt.Sprintf("%x-%x-%x-%x-%x", s[:4], s[4:6], s[6:8], s[8:10], s[10:16]))
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
}

package haau3

// The pharmacy views: each matched HealthcareService as one row, with the plain values read from it
// and from the Organization and store the page holds for it, what Medicare Part D says of it, and the
// networks that list it; Outcomes, a search page's own OperationOutcomes; and the HealthcareService
// search helper, which sends both includes a pharmacy search serves and nothing else.

import (
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/haau3/haau3-go/fhir"
	"github.com/haau3/haau3-go/internal/includes"
)

const (
	pharmCategory = "http://terminology.hl7.org/CodeSystem/ndh-healthcare-service-category"
	listingURL    = "https://fhir.haau3.com/platform/StructureDefinition/part-d-listing"
	networkURL    = "http://hl7.org/fhir/us/ndh/StructureDefinition/base-ext-network-reference"
)

// pharmacyService is a pharmacy's service, naming its Organization and store by the NPI given.
func pharmacyService(npi string) *fhir.HealthcareService {
	return &fhir.HealthcareService{
		ID:         new("HealthcareService-" + npi),
		Active:     new(true),
		Category:   []fhir.CodeableConcept{{Coding: []fhir.Coding{{System: new(pharmCategory), Code: new("pharm")}}}},
		ProvidedBy: ref("Organization/Organization-" + npi),
		Location:   []fhir.Reference{*ref("Location/Location-" + npi)},
		Name:       new("Corner Pharmacy " + npi),
	}
}

func pharmacyOrganization(npi string) *fhir.Organization {
	return &fhir.Organization{
		ID:         new("Organization-" + npi),
		Identifier: []fhir.Identifier{{System: new(npiSystem), Value: new(npi)}},
		Name:       new("Corner Pharmacy LLC " + npi),
	}
}

func pharmacyStore(npi string) *fhir.Location {
	return &fhir.Location{
		ID:      new("Location-" + npi),
		Address: &fhir.Address{Line: []string{npi[len(npi)-3:] + " Main St"}, City: new("Springfield"), State: new("IL")},
	}
}

// onePharmacy is one pharmacy's page, with its Organization and store included.
func onePharmacy(service *fhir.HealthcareService, organization *fhir.Organization, store *fhir.Location) *fhir.Bundle {
	return searchPage([]fhir.Resource{service}, organization, store)
}

func mustPharmacyViews(t *testing.T, page *fhir.Bundle) []PharmacyView {
	t.Helper()
	views, err := PharmacyViews(page)
	if err != nil {
		t.Fatal(err)
	}
	return views
}

func rowOf(t *testing.T, service *fhir.HealthcareService, organization *fhir.Organization, store *fhir.Location) PharmacyView {
	t.Helper()
	views := mustPharmacyViews(t, onePharmacy(service, organization, store))
	if len(views) != 1 {
		t.Fatalf("%d rows", len(views))
	}
	return views[0]
}

func listedExtension(listed bool, asOf, contractYear string) fhir.Extension {
	return fhir.Extension{URL: new(listingURL), Extension: []fhir.Extension{
		{URL: new("listed"), ValueBoolean: new(listed)},
		{URL: new("asOf"), ValueDate: new(asOf)},
		{URL: new("contractYear"), ValueDate: new(contractYear)},
	}}
}

func networkExtension(reference, display string) fhir.Extension {
	r := ref(reference)
	if display != "" {
		r.Display = new(display)
	}
	return fhir.Extension{URL: new(networkURL), ValueReference: r}
}

func withSelf(page *fhir.Bundle, self string) *fhir.Bundle {
	page.Link = []fhir.BundleLink{{Relation: new("self"), URL: new(self)}}
	return page
}

func wantNotSent(t *testing.T, err error, pattern string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Kind != KindNotSent {
		t.Fatalf("got %v, want an *Error of KindNotSent", err)
	}
	if !regexp.MustCompile(pattern).MatchString(e.Error()) {
		t.Errorf("message %q does not say %q", e.Error(), pattern)
	}
}

// The spec's own example answer.

func TestTheSpecsPharmacyExampleGivesEachPharmacyARowWithItsNPIStoreAndPartDListing(t *testing.T) {
	page := exampleAnswer(t, "searchHealthcareService")
	rows := mustPharmacyViews(t, page)
	matched := Matches[*fhir.HealthcareService](page)
	if len(rows) != len(matched) || len(rows) < 2 {
		t.Fatalf("%d rows for %d matches", len(rows), len(matched))
	}
	for _, row := range rows {
		if len(row.NPI) != 10 || row.Organization == nil || deref(row.Organization.ID) != "Organization-pharmacy-"+row.NPI {
			t.Errorf("NPI %q, organization %v", row.NPI, row.Organization)
		}
		if len(row.Locations) != 1 || row.Address == nil || !strings.HasPrefix(deref(row.Address.PostalCode), "33131") {
			t.Errorf("locations %d, address %v", len(row.Locations), row.Address)
		}
		if row.Name == "" || row.Phone == "" || row.Active == nil || !*row.Active || len(row.Specialties) == 0 {
			t.Errorf("name %q, phone %q, active %v, specialties %v", row.Name, row.Phone, row.Active, row.Specialties)
		}
		if row.PartD == nil || len(row.PartD.AsOf) != 7 || len(row.PartD.ContractYear) != 4 {
			t.Errorf("part D %+v", row.PartD)
		}
		// A search not narrowed by network names none.
		if len(row.Networks) != 0 || row.Preferred != nil {
			t.Errorf("networks %v, preferred %v", row.Networks, row.Preferred)
		}
		for _, r := range []fhir.Resource{row.Service, row.Organization, row.Locations[0]} {
			if !heldIn(page, r) {
				t.Errorf("%s is not the page's own", r.ResourceType())
			}
		}
	}
	if got := Outcomes(page); len(got) != 0 {
		t.Errorf("outcomes %v", got)
	}
}

// The plain values.

func TestThePharmacyNPIIsTheOrganizationsIdentifierInTheNPISystemOnlyTheFirstWithAValue(t *testing.T) {
	org := pharmacyOrganization("1000000001")
	org.Identifier = []fhir.Identifier{
		{System: new("http://example.com/store-number"), Value: new("42")},
		{System: new(npiSystem)},
		{System: new(npiSystem), Value: new("  ")},
		{System: new(npiSystem), Value: new("1000000002")},
	}
	if got := rowOf(t, pharmacyService("1000000001"), org, pharmacyStore("1000000001")).NPI; got != "1000000002" {
		t.Errorf("NPI %q", got)
	}
	org.Identifier = []fhir.Identifier{{System: new("http://example.com/store-number"), Value: new("1000000001")}}
	if got := rowOf(t, pharmacyService("1000000001"), org, pharmacyStore("1000000001")).NPI; got != "" {
		t.Errorf("NPI %q from another system", got)
	}
}

func TestThePharmacyNameIsTheServicesOrElseTheOrganizations(t *testing.T) {
	for _, name := range []*string{nil, new(""), new("   ")} {
		service := pharmacyService("1000000001")
		service.Name = name
		if got := rowOf(t, service, pharmacyOrganization("1000000001"), pharmacyStore("1000000001")).Name; got != "Corner Pharmacy LLC 1000000001" {
			t.Errorf("name %q", got)
		}
	}
	if got := rowOf(t, pharmacyService("1000000001"), pharmacyOrganization("1000000001"), pharmacyStore("1000000001")).Name; got != "Corner Pharmacy 1000000001" {
		t.Errorf("name %q", got)
	}
}

func TestThePharmacyAddressIsTheFirstLocationWithOneOrElseTheOrganizationsFirst(t *testing.T) {
	service := pharmacyService("1000000001")
	service.Location = []fhir.Reference{*ref("Location/bare"), *ref("Location/Location-1000000001")}
	page := searchPage([]fhir.Resource{service}, pharmacyOrganization("1000000001"), &fhir.Location{ID: new("bare")}, pharmacyStore("1000000001"))
	row := mustPharmacyViews(t, page)[0]
	if row.Address == nil || !slices.Equal(row.Address.Line, []string{"001 Main St"}) || len(row.Locations) != 2 {
		t.Errorf("address %v from %d locations", row.Address, len(row.Locations))
	}

	orgAddress := fhir.Address{Line: []string{"9 Market Sq"}}
	org := pharmacyOrganization("1000000001")
	org.Address = []fhir.Address{{}, orgAddress}
	emptyStore := pharmacyStore("1000000001")
	emptyStore.Address = &fhir.Address{}
	if got := rowOf(t, pharmacyService("1000000001"), org, emptyStore).Address; got == nil || !reflect.DeepEqual(*got, orgAddress) {
		t.Errorf("address %v", got)
	}
	emptyStore.Address = nil
	if got := rowOf(t, pharmacyService("1000000001"), pharmacyOrganization("1000000001"), emptyStore).Address; got != nil {
		t.Errorf("address %v", got)
	}
	// Both have one: the store's.
	withAddress := pharmacyOrganization("1000000001")
	withAddress.Address = []fhir.Address{orgAddress}
	if got := rowOf(t, pharmacyService("1000000001"), withAddress, pharmacyStore("1000000001")).Address; got == nil || !slices.Equal(got.Line, []string{"001 Main St"}) {
		t.Errorf("address %v, want the store's", got)
	}
}

func TestThePharmacyPhoneIsTheFirstOfTheServiceThenItsLocationsThenItsOrganization(t *testing.T) {
	fax := fhir.ContactPoint{System: new("fax"), Value: new("555-0100")}
	phone := func(v string) fhir.ContactPoint { return fhir.ContactPoint{System: new("phone"), Value: new(v)} }
	service, store, org := pharmacyService("1000000001"), pharmacyStore("1000000001"), pharmacyOrganization("1000000001")
	service.Telecom = []fhir.ContactPoint{fax, phone(""), phone("555-0101")}
	store.Telecom = []fhir.ContactPoint{phone("555-0102")}
	org.Telecom = []fhir.ContactPoint{phone("555-0103")}
	for _, c := range []struct {
		service []fhir.ContactPoint
		store   []fhir.ContactPoint
		want    string
	}{
		{service.Telecom, store.Telecom, "555-0101"},
		{[]fhir.ContactPoint{fax}, store.Telecom, "555-0102"},
		{nil, nil, "555-0103"},
	} {
		service.Telecom, store.Telecom = c.service, c.store
		if got := rowOf(t, service, org, store).Phone; got != c.want {
			t.Errorf("phone %q, want %q", got, c.want)
		}
	}
	org.Telecom = nil
	if got := rowOf(t, service, org, store).Phone; got != "" {
		t.Errorf("phone %q", got)
	}
}

func TestThePharmacyIsActiveAsItSaysAndHasEveryNUCCCodingInOrder(t *testing.T) {
	service := pharmacyService("1000000001")
	service.Active = new(false)
	general := fhir.Coding{System: new(nuccTaxonomy), Code: new("333600000X")}
	retail := fhir.Coding{System: new(nuccTaxonomy), Code: new("3336C0003X")}
	service.Specialty = []fhir.CodeableConcept{
		{Coding: []fhir.Coding{general, {System: new("http://snomed.info/sct"), Code: new("264372000")}}},
		{Text: new("no coding")},
		{Coding: []fhir.Coding{retail}},
	}
	row := rowOf(t, service, pharmacyOrganization("1000000001"), pharmacyStore("1000000001"))
	if row.Active == nil || *row.Active || !reflect.DeepEqual(row.Specialties, []fhir.Coding{general, retail}) {
		t.Errorf("active %v, specialties %v", row.Active, row.Specialties)
	}
	service.Active, service.Specialty = nil, nil
	row = rowOf(t, service, pharmacyOrganization("1000000001"), pharmacyStore("1000000001"))
	if row.Active != nil || row.Specialties == nil || len(row.Specialties) != 0 {
		t.Errorf("active %v, specialties %#v", row.Active, row.Specialties)
	}
}

// What Medicare Part D says.

func TestPartDIsTheListingsThreePartsAsServedListedOrNot(t *testing.T) {
	for _, listed := range []bool{true, false} {
		service := pharmacyService("1000000001")
		service.Extension = []fhir.Extension{listedExtension(listed, "2026-11", "2027")}
		got := rowOf(t, service, pharmacyOrganization("1000000001"), pharmacyStore("1000000001")).PartD
		if got == nil || *got != (PartDListing{Listed: listed, AsOf: "2026-11", ContractYear: "2027"}) {
			t.Errorf("part D %+v", got)
		}
	}
}

func TestPartDIsNilNotKnownWithoutAWholeListingAndTheFirstWholeOneIsRead(t *testing.T) {
	missing := fhir.Extension{URL: new(listingURL), Extension: []fhir.Extension{
		{URL: new("listed"), ValueBoolean: new(true)}, {URL: new("asOf"), ValueDate: new("2026-11")},
	}}
	wrongType := fhir.Extension{URL: new(listingURL), Extension: []fhir.Extension{
		{URL: new("listed"), ValueString: new("true")}, {URL: new("asOf"), ValueDate: new("2026-11")}, {URL: new("contractYear"), ValueDate: new("2027")},
	}}
	blank := listedExtension(true, " ", "2027")
	elsewhere := listedExtension(true, "2026-11", "2027")
	elsewhere.URL = new("https://example.com/StructureDefinition/part-d-listing")
	for _, extensions := range [][]fhir.Extension{nil, {missing}, {wrongType}, {blank}, {elsewhere}} {
		service := pharmacyService("1000000001")
		service.Extension = extensions
		if got := rowOf(t, service, pharmacyOrganization("1000000001"), pharmacyStore("1000000001")).PartD; got != nil {
			t.Errorf("part D %+v from %v", got, extensions)
		}
	}
	service := pharmacyService("1000000001")
	service.Extension = []fhir.Extension{missing, listedExtension(false, "2026-11", "2027")}
	if got := rowOf(t, service, pharmacyOrganization("1000000001"), pharmacyStore("1000000001")).PartD; got == nil || got.Listed {
		t.Errorf("part D %+v", got)
	}
	// Two whole listings: the first.
	service.Extension = []fhir.Extension{listedExtension(true, "2026-11", "2027"), listedExtension(false, "2026-12", "2027")}
	if got := rowOf(t, service, pharmacyOrganization("1000000001"), pharmacyStore("1000000001")).PartD; got == nil || !got.Listed || got.AsOf != "2026-11" {
		t.Errorf("part D %+v, want the first", got)
	}
	// A part repeated: the first of its url, so a first part that is not usable leaves the listing unknown.
	repeated := fhir.Extension{URL: new(listingURL), Extension: []fhir.Extension{
		{URL: new("listed"), ValueString: new("true")}, {URL: new("listed"), ValueBoolean: new(true)},
		{URL: new("asOf"), ValueDate: new(" ")}, {URL: new("asOf"), ValueDate: new("2026-11")},
		{URL: new("contractYear"), ValueDate: new("2027")},
	}}
	service.Extension = []fhir.Extension{repeated}
	if got := rowOf(t, service, pharmacyOrganization("1000000001"), pharmacyStore("1000000001")).PartD; got != nil {
		t.Errorf("part D %+v from repeated parts", got)
	}
	// Only listed repeated, its first not a boolean: unknown, though a later one is.
	listedTwice := fhir.Extension{URL: new(listingURL), Extension: []fhir.Extension{
		{URL: new("listed"), ValueString: new("true")}, {URL: new("listed"), ValueBoolean: new(true)},
		{URL: new("asOf"), ValueDate: new("2026-11")}, {URL: new("contractYear"), ValueDate: new("2027")},
	}}
	service.Extension = []fhir.Extension{listedTwice}
	if got := rowOf(t, service, pharmacyOrganization("1000000001"), pharmacyStore("1000000001")).PartD; got != nil {
		t.Errorf("part D %+v from a listed part repeated", got)
	}
}

// The networks that list it.

func TestEachPartDNetworkIsNamedWithItsPlanAndKindReadFromItsIDAndEachComesOnce(t *testing.T) {
	service := pharmacyService("1000000001")
	service.Extension = []fhir.Extension{
		listedExtension(true, "2026-11", "2027"),
		networkExtension("Organization/Organization-part-d-H2406-013-000-retail", "A plan: retail pharmacies, 2027"),
		networkExtension(apiFHIRBase+"/Organization/Organization-part-d-S5743-001-000-mail-order", ""),
		networkExtension("Organization/Organization-part-d-S5743-001-000-mail-order/_history/2", "A plan: mail order, 2027"),
		networkExtension("Organization/Organization-ea579d05-454e-4359-8751-900c940a599a", "A directory network"),
		networkExtension("Organization/Organization-part-d-S5743-001-000-specialty", ""),
		networkExtension("Organization/Organization-part-d-S5743-1-0-retail", ""),
		networkExtension("Organization/Organization-part-d-S5743-001-000-retailx", ""),
		networkExtension("Organization/Organization-ea579d05-454e-4359-8751-900c940a599a", "Another name for it"),
		networkExtension("https://ehr.example/api/FHIR/R4/Organization/Organization-part-d-S5743-001-000-retail", ""),
		// Left out: no Organization by id.
		networkExtension("Location/Location-1000000001", ""),
		networkExtension("#contained", ""),
		{URL: new(networkURL), ValueReference: &fhir.Reference{Identifier: &fhir.Identifier{Value: new("network-7")}}},
		{URL: new("http://example.com/StructureDefinition/network"), ValueReference: ref("Organization/Organization-part-d-H2406-013-000-preferred-retail")},
	}
	want := []PharmacyNetwork{
		{ID: "Organization-part-d-H2406-013-000-retail", Name: "A plan: retail pharmacies, 2027", Plan: "H2406-013-000", Kind: PartDRetail},
		{ID: "Organization-part-d-S5743-001-000-mail-order", Name: "A plan: mail order, 2027", Plan: "S5743-001-000", Kind: PartDMailOrder},
		{ID: "Organization-ea579d05-454e-4359-8751-900c940a599a", Name: "A directory network"},
		{ID: "Organization-part-d-S5743-001-000-specialty"},
		{ID: "Organization-part-d-S5743-1-0-retail"},
		{ID: "Organization-part-d-S5743-001-000-retailx"},
		{ID: "Organization-part-d-S5743-001-000-retail", Plan: "S5743-001-000", Kind: PartDRetail},
	}
	if got := rowOf(t, service, pharmacyOrganization("1000000001"), pharmacyStore("1000000001")).Networks; !reflect.DeepEqual(got, want) {
		t.Errorf("networks\n%+v\nwant\n%+v", got, want)
	}
}

func TestPreferredSaysWhetherAPartDNetworkIsPreferredRetailOrPreferredMailOrder(t *testing.T) {
	preferredOfIDs := func(ids ...string) *bool {
		service := pharmacyService("1000000001")
		for _, id := range ids {
			service.Extension = append(service.Extension, networkExtension("Organization/"+id, ""))
		}
		return rowOf(t, service, pharmacyOrganization("1000000001"), pharmacyStore("1000000001")).Preferred
	}
	show := func(b *bool) string {
		if b == nil {
			return "nil"
		}
		if *b {
			return "true"
		}
		return "false"
	}
	for _, c := range []struct {
		ids  []string
		want string
	}{
		{[]string{"Organization-part-d-H2406-013-000-retail", "Organization-part-d-H2406-013-000-preferred-retail"}, "true"},
		{[]string{"Organization-part-d-H2406-013-000-mail-order", "Organization-part-d-H2406-013-000-preferred-mail-order"}, "true"},
		{[]string{"Organization-part-d-H2406-013-000-retail"}, "false"},
		{[]string{"Organization-part-d-H2406-013-000-mail-order"}, "false"},
		{nil, "nil"},
		{[]string{"Organization-ea579d05-454e-4359-8751-900c940a599a"}, "nil"},
		{[]string{"Organization-ea579d05-454e-4359-8751-900c940a599a", "Organization-part-d-H2406-013-000-retail"}, "false"},
	} {
		if got := show(preferredOfIDs(c.ids...)); got != c.want {
			t.Errorf("preferred %s for %v, want %s", got, c.ids, c.want)
		}
	}
}

// What the page holds.

func TestAPharmacyNamingARecordThePageDoesNotHoldIsAnErrorNamingTheHelper(t *testing.T) {
	_, err := PharmacyViews(searchPage([]fhir.Resource{pharmacyService("1000000001")}, pharmacyStore("1000000001")))
	wantNotSent(t, err, `names an Organization the page does not hold.*SearchHealthcareServiceWithIncludes`)
	_, err = PharmacyViews(searchPage([]fhir.Resource{pharmacyService("1000000001")}, pharmacyOrganization("1000000001")))
	wantNotSent(t, err, `names a Location the page does not hold.*SearchHealthcareServiceWithIncludes`)
}

func TestTheSpecsPharmacyExampleSearchedWithoutItsIncludesIsAnError(t *testing.T) {
	page := exampleAnswer(t, "searchHealthcareService")
	self := ""
	for _, link := range page.Link {
		if deref(link.Relation) == "self" {
			self = regexp.MustCompile(`&_include=[^&]*`).ReplaceAllString(deref(link.URL), "")
		}
	}
	page.Entry = slices.DeleteFunc(page.Entry, func(e fhir.BundleEntry) bool { return !isMatch(e) })
	_, err := PharmacyViews(withSelf(page, self))
	wantNotSent(t, err, `names an Organization the page does not hold`)
}

func TestWhetherAMissingRecordWasAskedForIsReadFromThePagesSelfLink(t *testing.T) {
	missingStore := func() *fhir.Bundle {
		return searchPage([]fhir.Resource{pharmacyService("1000000001")}, pharmacyOrganization("1000000001"))
	}
	search := apiFHIRBase + "/HealthcareService?service-category=pharm&location.address-postalcode=62701"
	for _, self := range []string{search + "&_include=HealthcareService%3Aorganization", apiFHIRBase + "/HealthcareService?specialty=3336C0003X", "http://[not a url"} {
		_, err := PharmacyViews(withSelf(missingStore(), self))
		wantNotSent(t, err, `names a Location the page does not hold`)
	}
	// Asked for and still missing: left out, since the fix the message names would change nothing.
	asked := mustPharmacyViews(t, withSelf(missingStore(), search+"&_include=HealthcareService%3Aorganization&_include=HealthcareService%3Alocation"))
	if len(asked[0].Locations) != 0 || asked[0].NPI != "1000000001" {
		t.Errorf("locations %v, NPI %q", asked[0].Locations, asked[0].NPI)
	}
	// A page from the directory's own search, which cannot ask for includes, is never an error.
	directory := mustPharmacyViews(t, withSelf(missingStore(), apiFHIRBase+"/HealthcareService?location=Location/Location-6e138dc1"))
	if len(directory[0].Locations) != 0 {
		t.Errorf("locations %v", directory[0].Locations)
	}
	// Both includes asked for in one value, separated by a comma.
	commaJoined := mustPharmacyViews(t, withSelf(missingStore(), search+"&_include=HealthcareService%3Aorganization%2CHealthcareService%3Alocation"))
	if len(commaJoined[0].Locations) != 0 {
		t.Errorf("locations %v", commaJoined[0].Locations)
	}
	// A self link with no URL says nothing: today's rule.
	noURL := missingStore()
	noURL.Link = []fhir.BundleLink{{Relation: new("self")}}
	_, err0 := PharmacyViews(noURL)
	wantNotSent(t, err0, `names a Location the page does not hold`)
	// A self link with a port out of range is no URL: today's rule.
	_, err := PharmacyViews(withSelf(missingStore(), "http://x:99999/HealthcareService?location=Location/x"))
	wantNotSent(t, err, `names a Location the page does not hold`)
}

func TestABlankReferenceNamesNothingSoAPharmacyWhoseReferenceIsBlankIsNoError(t *testing.T) {
	for _, providedBy := range []*fhir.Reference{nil, {Identifier: &fhir.Identifier{System: new(npiSystem), Value: new("1000000001")}}} {
		service := pharmacyService("1000000001")
		service.ProvidedBy = providedBy
		row := mustPharmacyViews(t, searchPage([]fhir.Resource{service}, pharmacyStore("1000000001")))[0]
		if row.Organization != nil || row.Address == nil {
			t.Errorf("organization %v, address %v", row.Organization, row.Address)
		}
	}
	for _, blank := range []string{"", "   "} {
		service := pharmacyService("1000000001")
		service.ProvidedBy = ref(blank)
		row := mustPharmacyViews(t, searchPage([]fhir.Resource{service}, pharmacyStore("1000000001")))[0]
		if row.Organization != nil {
			t.Errorf("organization %v for %q", row.Organization, blank)
		}
	}
}

func TestTheIncludesAreBlamedNotTheAddressesWhenThePageHoldsAnotherTypeWithTheID(t *testing.T) {
	lookalike := pharmacyStore("1000000001")
	lookalike.ID = new("Organization-1000000001")
	_, err := PharmacyViews(searchPage([]fhir.Resource{pharmacyService("1000000001")}, lookalike))
	wantNotSent(t, err, `names an Organization the page does not hold`)
}

func TestARecordHeldWhereFHIRsRulesDoNotFindItIsSaidSoRatherThanBlamedOnTheIncludes(t *testing.T) {
	page := searchPage([]fhir.Resource{pharmacyService("1000000001")}, pharmacyOrganization("1000000001"))
	page.Entry = append(page.Entry, entryAt("https://mirror.example/fhir/Location/Location-1000000001", pharmacyStore("1000000001"), "include"))
	_, err := PharmacyViews(page)
	wantNotSent(t, err, `names a Location the page holds, but not where FHIR's rules for a Bundle find it`)

	unaddressed := onePharmacy(pharmacyService("1000000001"), pharmacyOrganization("1000000001"), pharmacyStore("1000000001"))
	unaddressed.Entry[0].FullURL = nil
	_, err = PharmacyViews(unaddressed)
	wantNotSent(t, err, `names an Organization the page holds, but not where`)

	// A version the page does not hold.
	versionedService := pharmacyService("1000000001")
	versionedService.ProvidedBy = ref("Organization/Organization-1000000001/_history/2")
	versionedOrg := pharmacyOrganization("1000000001")
	versionedOrg.Meta = &fhir.Meta{VersionID: new("1")}
	_, err = PharmacyViews(onePharmacy(versionedService, versionedOrg, pharmacyStore("1000000001")))
	wantNotSent(t, err, `the page holds, but not where .* and the version a reference names`)

	// An absolute reference on another server whose path holds a capitalised segment before the type.
	deepBase := pharmacyService("1000000001")
	deepBase.ProvidedBy = ref("https://ehr.example/api/FHIR/R4/Organization/Organization-1000000001")
	deepBasePage := withSelf(onePharmacy(deepBase, pharmacyOrganization("1000000001"), pharmacyStore("1000000001")),
		apiFHIRBase+"/HealthcareService?service-category=pharm&_include=HealthcareService:organization&_include=HealthcareService:location")
	_, err = PharmacyViews(deepBasePage)
	wantNotSent(t, err, `names an Organization the page holds, but not where`)
}

func TestAReferenceToAnotherTypeIsLeftOutAndOneWhoseTypeItsAddressDoesNotSayCounts(t *testing.T) {
	service := pharmacyService("1000000001")
	service.ProvidedBy = ref("Practitioner/Practitioner-1")
	service.Location = []fhir.Reference{*ref("Organization/Organization-elsewhere"), *ref("Location/Location-1000000001")}
	row := rowOf(t, service, pharmacyOrganization("1000000001"), pharmacyStore("1000000001"))
	if row.Organization != nil || len(row.Locations) != 1 || deref(row.Locations[0].ID) != "Location-1000000001" {
		t.Errorf("organization %v, locations %v", row.Organization, row.Locations)
	}
	// Held, and of another type: left out, and the rest of the page kept.
	crossed := pharmacyService("1000000002")
	crossed.ProvidedBy = ref("Location/Location-1000000002")
	page := searchPage([]fhir.Resource{crossed, pharmacyService("1000000003")},
		pharmacyOrganization("1000000002"), pharmacyStore("1000000002"), pharmacyOrganization("1000000003"), pharmacyStore("1000000003"))
	rows := mustPharmacyViews(t, page)
	if rows[0].Organization != nil || rows[0].NPI != "" || rows[1].NPI != "1000000003" {
		t.Errorf("rows %+v", rows)
	}
	absoluteWrongType := pharmacyService("1000000001")
	absoluteWrongType.ProvidedBy = ref("https://ehr.example/api/FHIR/R4/Location/L9")
	if row := mustPharmacyViews(t, searchPage([]fhir.Resource{absoluteWrongType}, pharmacyStore("1000000001")))[0]; row.Organization != nil {
		t.Errorf("organization %v", row.Organization)
	}
	// A type name with something before it is no type: taken as the one it should be.
	glued := pharmacyService("1000000001")
	glued.ProvidedBy = ref("https://example.org/fhir/xLocation/abc")
	_, err := PharmacyViews(searchPage([]fhir.Resource{glued}, pharmacyStore("1000000001")))
	wantNotSent(t, err, `names an Organization the page does not hold`)
	byUUID := pharmacyService("1000000001")
	byUUID.ProvidedBy = ref("urn:uuid:3f2504e0-4f89-11d3-9a0c-0305e82c3301")
	_, err = PharmacyViews(searchPage([]fhir.Resource{byUUID}, pharmacyStore("1000000001")))
	wantNotSent(t, err, `names an Organization the page does not hold`)
}

func TestAServiceThatIsNotAPharmacyLeavesOutWhatThePageDoesNotHold(t *testing.T) {
	directory := &fhir.HealthcareService{
		ID:        new("HealthcareService-0009bcae"),
		Location:  []fhir.Reference{*ref("Location/Location-6e138dc1")},
		Extension: []fhir.Extension{networkExtension("Organization/Organization-ea579d05-454e-4359-8751-900c940a599a", "")},
	}
	otherCategory := pharmacyService("1000000003")
	otherCategory.Category = []fhir.CodeableConcept{{Coding: []fhir.Coding{{System: new(pharmCategory), Code: new("prov")}}}}
	elsewhere := pharmacyService("1000000004")
	elsewhere.Category = []fhir.CodeableConcept{{Coding: []fhir.Coding{{System: new("http://example.com/categories"), Code: new("pharm")}}}}
	rows := mustPharmacyViews(t, searchPage([]fhir.Resource{directory, otherCategory, elsewhere}))
	for _, row := range rows {
		if row.Organization != nil || len(row.Locations) != 0 || row.NPI != "" || row.Address != nil || row.PartD != nil {
			t.Errorf("row %+v", row)
		}
	}
	if len(rows) != 3 || len(rows[0].Networks) != 1 || rows[0].Preferred != nil {
		t.Errorf("rows %+v", rows)
	}
}

func TestAPharmacysContainedOrganizationAndStoreAreFoundInTheService(t *testing.T) {
	service := pharmacyService("1000000001")
	org, store := pharmacyOrganization("1000000001"), pharmacyStore("1000000001")
	org.ID, store.ID = new("org"), new("store")
	service.Contained = []fhir.Resource{org, store}
	service.ProvidedBy = ref("#org")
	service.Location = []fhir.Reference{*ref("#store"), *ref("#gone")}
	row := mustPharmacyViews(t, searchPage([]fhir.Resource{service}))[0]
	if row.NPI != "1000000001" || len(row.Locations) != 1 || deref(row.Locations[0].ID) != "store" {
		t.Errorf("NPI %q, locations %v", row.NPI, row.Locations)
	}
}

func TestAPharmacysLocationsComeOnceInTheOrderItNamesThem(t *testing.T) {
	service := pharmacyService("1000000001")
	service.Location = []fhir.Reference{*ref("Location/b"), *ref("Location/a"), *ref(apiFHIRBase + "/Location/b")}
	a, b := pharmacyStore("1000000002"), pharmacyStore("1000000003")
	a.ID, b.ID = new("a"), new("b")
	row := mustPharmacyViews(t, searchPage([]fhir.Resource{service}, pharmacyOrganization("1000000001"), a, b))[0]
	if len(row.Locations) != 2 || row.Locations[0] != b || row.Locations[1] != a {
		t.Errorf("locations %v", row.Locations)
	}
}

func TestPharmacyViewsIsAnErrorWhenTwoEntriesCouldBeTheOneAReferenceNames(t *testing.T) {
	page := onePharmacy(pharmacyService("1000000001"), pharmacyOrganization("1000000001"), pharmacyStore("1000000001"))
	page.Entry = append(page.Entry, entryAt(apiFHIRBase+"/Organization/Organization-1000000001", pharmacyOrganization("1000000001"), "include"))
	_, err := PharmacyViews(page)
	wantNotSent(t, err, `ambiguous`)
}

func TestTheRowsAreOnlyThePagesHealthcareServiceMatches(t *testing.T) {
	page := searchPage([]fhir.Resource{pharmacyService("1000000001"), pharmacyOrganization("1000000005")}, pharmacyOrganization("1000000001"), pharmacyStore("1000000001"), pharmacyService("1000000009"))
	page.Entry = append(page.Entry, fhir.BundleEntry{Resource: &fhir.OperationOutcome{}, Search: &fhir.BundleSearch{Mode: new("outcome")}})
	rows := mustPharmacyViews(t, page)
	if len(rows) != 1 || deref(rows[0].Service.ID) != "HealthcareService-1000000001" {
		t.Errorf("rows %+v", rows)
	}
	if rows := mustPharmacyViews(t, &fhir.Bundle{}); rows == nil || len(rows) != 0 {
		t.Errorf("rows of an empty page %#v", rows)
	}
	if rows := mustPharmacyViews(t, nil); len(rows) != 0 {
		t.Errorf("rows of no page %#v", rows)
	}
}

func TestAPharmacyRowMarshalsWithTheTypeScriptSDKsFieldNames(t *testing.T) {
	service := pharmacyService("1000000001")
	service.Extension = []fhir.Extension{listedExtension(true, "2026-11", "2027"), networkExtension("Organization/Organization-part-d-H2406-013-000-retail", "")}
	service.Telecom = []fhir.ContactPoint{{System: new("phone"), Value: new("555-0101")}}
	row := rowOf(t, service, pharmacyOrganization("1000000001"), pharmacyStore("1000000001"))
	data, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	keys := slices.Sorted(maps.Keys(fields))
	if want := []string{"active", "address", "name", "networks", "npi", "organization", "partD", "phone", "preferred", "service", "specialties", "locations"}; !slices.Equal(keys, slices.Sorted(slices.Values(want))) {
		t.Errorf("keys %v, want %v", keys, slices.Sorted(slices.Values(want)))
	}
	var networks []map[string]json.RawMessage
	if err := json.Unmarshal(fields["networks"], &networks); err != nil || len(networks) != 1 {
		t.Fatalf("networks %s", fields["networks"])
	}
	if keys := slices.Sorted(maps.Keys(networks[0])); !slices.Equal(keys, []string{"id", "kind", "plan"}) {
		t.Errorf("network keys %v", keys)
	}
	if string(fields["partD"]) != `{"listed":true,"asOf":"2026-11","contractYear":"2027"}` {
		t.Errorf("partD %s", fields["partD"])
	}
}

// A search page's own OperationOutcomes.

func TestOutcomesAreEachEntryWhoseSearchModeIsOutcomeInOrder(t *testing.T) {
	information := &fhir.OperationOutcome{Issue: []fhir.OperationOutcomeIssue{{Severity: new("information")}}}
	warning := &fhir.OperationOutcome{Issue: []fhir.OperationOutcomeIssue{{Severity: new("warning")}}}
	page := onePharmacy(pharmacyService("1000000001"), pharmacyOrganization("1000000001"), pharmacyStore("1000000001"))
	page.Entry = append(page.Entry,
		fhir.BundleEntry{Resource: warning, Search: &fhir.BundleSearch{Mode: new("outcome")}},
		fhir.BundleEntry{Resource: information, Search: &fhir.BundleSearch{Mode: new("outcome")}},
		// Neither a match nor an include is an outcome, nor an entry marked outcome holding another resource.
		fhir.BundleEntry{Resource: &fhir.OperationOutcome{}, Search: &fhir.BundleSearch{Mode: new("match")}},
		fhir.BundleEntry{Resource: &fhir.OperationOutcome{}, Search: &fhir.BundleSearch{Mode: new("include")}},
		fhir.BundleEntry{Resource: pharmacyOrganization("1000000007"), Search: &fhir.BundleSearch{Mode: new("outcome")}},
		fhir.BundleEntry{Search: &fhir.BundleSearch{Mode: new("outcome")}},
	)
	got := Outcomes(page)
	if len(got) != 2 || got[0] != warning || got[1] != information {
		t.Errorf("outcomes %v", got)
	}
	var typedNil *fhir.OperationOutcome
	page.Entry = append(page.Entry, fhir.BundleEntry{Resource: typedNil, Search: &fhir.BundleSearch{Mode: new("outcome")}})
	if got := Outcomes(page); len(got) != 2 {
		t.Errorf("outcomes %v with a typed nil", got)
	}
	if got := Outcomes(nil); got == nil || len(got) != 0 {
		t.Errorf("outcomes of no page %#v", got)
	}
	if got := Matches[*fhir.OperationOutcome](&fhir.Bundle{Entry: page.Entry[3:5]}); len(got) != 0 {
		t.Errorf("matches %v", got)
	}
}

// The search helper.

func TestSearchHealthcareServiceWithIncludesSendsTheCallersParametersAndBothIncludesAndNothingElse(t *testing.T) {
	rec := record(fhirReply(200, emptySearch))
	var info ResponseInfo
	_, err := testClient(t, rec).SearchHealthcareServiceWithIncludes(t.Context(), SearchHealthcareServiceWithIncludesParams{
		ServiceCategory:           new("pharm"),
		Network:                   new("Organization-part-d-H2406-013-000-retail"),
		LocationAddressPostalcode: new("33131"),
		Count:                     new(5),
	}, WithHeader("X-Extra", "pharmacy"), WithResponseInfo(&info))
	if err != nil {
		t.Fatal(err)
	}
	if rec.last().URL.Path != "/v1/fhir/r4/HealthcareService" || rec.last().Header.Get("X-Extra") != "pharmacy" || info.Status != 200 {
		t.Errorf("path %s, header %q, info %+v", rec.last().URL.Path, rec.last().Header.Get("X-Extra"), info)
	}
	want := url.Values{
		"service-category": {"pharm"}, "network": {"Organization-part-d-H2406-013-000-retail"},
		"location.address-postalcode": {"33131"}, "_count": {"5"},
		"_include": {"HealthcareService:organization", "HealthcareService:location"},
	}
	if got := helperQuery(t, rec); !reflect.DeepEqual(got, map[string][]string(want)) {
		t.Errorf("sent %v", got)
	}
}

func TestTheHealthcareServiceHelperCopiesEveryFieldAndANewListOfIncludes(t *testing.T) {
	given := filled(reflect.TypeFor[SearchHealthcareServiceWithIncludesParams]())
	sent := reflect.ValueOf(given.Interface().(SearchHealthcareServiceWithIncludesParams).search(includes.HealthcareService))
	for i := range given.NumField() {
		name := given.Type().Field(i).Name
		if !reflect.DeepEqual(given.Field(i).Interface(), sent.FieldByName(name).Interface()) {
			t.Errorf("%s did not reach the search", name)
		}
	}
	got := SearchHealthcareServiceWithIncludesParams{}.search(includes.HealthcareService)
	if !slices.Equal(got.Include, includes.HealthcareService.Include) {
		t.Errorf("includes %v", got.Include)
	}
	got.Include[0] = "changed"
	if includes.HealthcareService.Include[0] != "HealthcareService:organization" {
		t.Error("the helper's includes are shared with a call")
	}
}

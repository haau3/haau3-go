package haau3

import (
	"context"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/haau3/haau3-go/fhir"
	"github.com/haau3/haau3-go/internal/includes"
)

// Where SMART Scheduling Links 1.0.0 publishes its extensions. The views read these URLs only.
const (
	smartSchedulingLinks = "http://hl7.org/fhir/uv/smart-scheduling-links/StructureDefinition/"
	bookingDeepLinkURL   = smartSchedulingLinks + "booking-deep-link"
	bookingPhoneURL      = smartSchedulingLinks + "booking-phone"
	patientTypeURL       = smartSchedulingLinks + "patient-type"

	// acceptingPatients is HL7's code system for whom a provider accepts.
	acceptingPatients = "http://terminology.hl7.org/CodeSystem/accepting-patients"
	// locationPhysicalType is HL7's code system for a Location's physical type, in which vi is a
	// virtual location.
	locationPhysicalType = "http://terminology.hl7.org/CodeSystem/location-physical-type"
)

// PatientType is whom a Slot accepts, as a code of HL7's accepting-patients code system
// (http://terminology.hl7.org/CodeSystem/accepting-patients), each constant named from the code's
// display there. "" is none.
type PatientType string

const (
	// AcceptingNewPatients is newpt: new and existing patients.
	AcceptingNewPatients PatientType = "newpt"
	// AcceptingExistingPatients is existptonly: existing patients only.
	AcceptingExistingPatients PatientType = "existptonly"
	// AcceptingExistingPatientsAndFamilies is existptfam: existing patients and their families.
	AcceptingExistingPatientsAndFamilies PatientType = "existptfam"
	// NotAcceptingPatients is nopt: no patients. The API serves no Slot that says so.
	NotAcceptingPatients PatientType = "nopt"
)

var patientTypes = []PatientType{AcceptingNewPatients, AcceptingExistingPatients, AcceptingExistingPatientsAndFamilies, NotAcceptingPatients}

// ScheduleView is one Schedule of a search page with the resources the page holds for it, side by
// side, each the FHIR resource the API served: the Locations it reaches and its provider, however
// its publisher named it. Each list keeps the order the Schedule names them in, holds each
// resource once, and is empty when the page holds none. The resources are the page's own; nothing
// is copied or replaced.
type ScheduleView struct {
	// Schedule is the Schedule.
	Schedule *fhir.Schedule `json:"schedule"`
	// Locations is every Location the Schedule reaches: its Location actors, then the Locations of
	// each HealthcareService it names. A PractitionerRole's own locations are not followed.
	Locations []*fhir.Location `json:"locations"`
	// PractitionerRoles is the PractitionerRoles the Schedule names.
	PractitionerRoles []*fhir.PractitionerRole `json:"practitionerRoles"`
	// Practitioners is the Practitioners the Schedule names, then the Practitioner behind each of its
	// PractitionerRoles.
	Practitioners []*fhir.Practitioner `json:"practitioners"`
	// HealthcareServices is the HealthcareServices the Schedule names.
	HealthcareServices []*fhir.HealthcareService `json:"healthcareServices"`
	// Virtual says whether the place is virtual: true when any of Locations has the physical type vi
	// (http://terminology.hl7.org/CodeSystem/location-physical-type), and false otherwise. A Location
	// is physical unless it says it is virtual, whether it states another physical type or none, and
	// a place that is both is two Locations, as SMART Scheduling Links models it.
	Virtual bool `json:"virtual"`
}

// SlotView is one matched Slot of a search page with its Schedule and everything a ScheduleView
// holds, side by side as FHIR resources, and three values read from the Slot's SMART Scheduling
// Links 1.0.0 extensions.
type SlotView struct {
	// Slot is the Slot.
	Slot *fhir.Slot `json:"slot"`
	ScheduleView
	// BookingLink is the Slot's booking link: its booking-deep-link extension's URL, or "".
	BookingLink string `json:"bookingLink,omitempty"`
	// BookingPhone is the phone number to book the Slot by: its booking-phone extension's value, or "".
	BookingPhone string `json:"bookingPhone,omitempty"`
	// PatientType is whom the Slot accepts, from its patient-type extension, as a code of HL7's
	// accepting-patients code system. "" when the Slot carries none, or one from another code
	// system, or a code that system does not have.
	PatientType PatientType `json:"patientType,omitempty"`
}

// SlotViews is each Slot a search page matched, in page order, with its Schedule, Locations and
// provider, and no request. Search with SearchSlotWithIncludes so the page holds them, and page with
// Pages. References resolve by FHIR's rules for a Bundle, as Resolve does, a contained resource from
// the entry that contains it. A resource the page does not hold, or one of another type than its
// element allows, is left out, so one bad record never fails the page.
//
// It returns an *Error of KindNotSent when a Slot names a Schedule the page does not hold (every
// Slot names one, so the search was made without its includes), and when two entries could each be
// the one a reference names.
//
//	page, err := client.SearchSlotWithIncludes(ctx, haau3.SearchSlotWithIncludesParams{LocationAddressState: new("MA")})
//	if err != nil {
//		return err
//	}
//	views, err := haau3.SlotViews(page)
//	if err != nil {
//		return err
//	}
//	for _, view := range views {
//		fmt.Println(*view.Slot.Start, view.BookingLink)
//	}
func SlotViews(page *fhir.Bundle) ([]SlotView, error) {
	views := []SlotView{}
	for _, slot := range Matches[*fhir.Slot](page) {
		found, err := follow(page, slot.Schedule, slot)
		if err != nil {
			return nil, err
		}
		schedule, ok := found.(*fhir.Schedule)
		if !ok {
			return nil, notSent("A Slot in this page names a Schedule the page does not hold. Every Slot names one, and a " +
				"search with its includes holds it: search with SearchSlotWithIncludes, or send _include=Slot:schedule.")
		}
		reached, err := reach(page, schedule)
		if err != nil {
			return nil, err
		}
		views = append(views, SlotView{
			Slot:         slot,
			ScheduleView: reached,
			BookingLink:  extensionValue(slot, bookingDeepLinkURL, func(e fhir.Extension) string { return deref(e.ValueURL) }),
			BookingPhone: extensionValue(slot, bookingPhoneURL, func(e fhir.Extension) string {
				if e.ValueContactPoint == nil {
					return ""
				}
				return deref(e.ValueContactPoint.Value)
			}),
			PatientType: extensionValue(slot, patientTypeURL, func(e fhir.Extension) PatientType {
				if e.ValueCoding == nil || deref(e.ValueCoding.System) != acceptingPatients {
					return ""
				}
				if code := PatientType(deref(e.ValueCoding.Code)); slices.Contains(patientTypes, code) {
					return code
				}
				return ""
			}),
		})
	}
	return views, nil
}

// ScheduleViews is each Schedule a search page matched, in page order, with its Locations and
// provider, by the rules SlotViews follows, and no request. Search with SearchScheduleWithIncludes so
// the page holds them. It returns an *Error of KindNotSent when two entries could each be the one a
// reference names.
func ScheduleViews(page *fhir.Bundle) ([]ScheduleView, error) {
	views := []ScheduleView{}
	for _, schedule := range Matches[*fhir.Schedule](page) {
		reached, err := reach(page, schedule)
		if err != nil {
			return nil, err
		}
		views = append(views, reached)
	}
	return views, nil
}

// SearchSlotWithIncludes is SearchSlot sending every include the Slot search serves: each Slot's
// Schedule, the Locations and provider the Schedule names, the Practitioner behind a PractitionerRole
// and the Location of a HealthcareService, so SlotViews finds them in the page. It sends nothing else:
// the status, the start and the page size keep the API's defaults. Its parameters are the Slot
// search's, less the includes, so it takes none; to send your own, call SearchSlot. Options are a
// call's, as for SearchSlot.
func (c *Client) SearchSlotWithIncludes(ctx context.Context, params SearchSlotWithIncludesParams, opts ...Option) (*fhir.Bundle, error) {
	return c.SearchSlot(ctx, params.search(includes.Slot), opts...)
}

// SearchScheduleWithIncludes is SearchSchedule sending every include the Schedule search serves: the
// Locations and provider each Schedule names, the Practitioner behind a PractitionerRole and the
// Location of a HealthcareService, so ScheduleViews finds them in the page. It sends nothing else.
// Its parameters are the Schedule search's, less the includes; to send your own, call
// SearchSchedule.
func (c *Client) SearchScheduleWithIncludes(ctx context.Context, params SearchScheduleWithIncludesParams, opts ...Option) (*fhir.Bundle, error) {
	return c.SearchSchedule(ctx, params.search(includes.Schedule), opts...)
}

// follow is the resource a reference names, found from `from` by FHIR's rules for a Bundle, with no
// request, or nil. A contained resource resolves from the entry that contains it (resolveIn finds
// it), so what a contained PractitionerRole names is found from the Schedule that contains both.
func follow(page *fhir.Bundle, reference *fhir.Reference, from fhir.Resource) (fhir.Resource, error) {
	found, err := resolveIn(page, referenceTarget(reference), from)
	if err != nil || isNilResource(found) {
		return nil, err
	}
	return found, nil
}

// reach is what a Schedule names and reaches in one page, found by FHIR's reference rules, with no
// request. A target of another type than its element allows is left out.
func reach(page *fhir.Bundle, schedule *fhir.Schedule) (ScheduleView, error) {
	view := ScheduleView{
		Schedule: schedule, Locations: []*fhir.Location{}, PractitionerRoles: []*fhir.PractitionerRole{},
		Practitioners: []*fhir.Practitioner{}, HealthcareServices: []*fhir.HealthcareService{},
	}
	for i := range schedule.Actor {
		found, err := follow(page, &schedule.Actor[i], schedule)
		if err != nil {
			return view, err
		}
		switch r := found.(type) {
		case *fhir.Location:
			view.Locations = once(view.Locations, r)
		case *fhir.PractitionerRole:
			view.PractitionerRoles = once(view.PractitionerRoles, r)
		case *fhir.Practitioner:
			view.Practitioners = once(view.Practitioners, r)
		case *fhir.HealthcareService:
			view.HealthcareServices = once(view.HealthcareServices, r)
		}
	}
	for _, role := range view.PractitionerRoles {
		found, err := follow(page, role.Practitioner, role)
		if err != nil {
			return view, err
		}
		if practitioner, ok := found.(*fhir.Practitioner); ok {
			view.Practitioners = once(view.Practitioners, practitioner)
		}
	}
	for _, service := range view.HealthcareServices {
		for i := range service.Location {
			found, err := follow(page, &service.Location[i], service)
			if err != nil {
				return view, err
			}
			if location, ok := found.(*fhir.Location); ok {
				view.Locations = once(view.Locations, location)
			}
		}
	}
	view.Virtual = slices.ContainsFunc(view.Locations, isVirtual)
	return view, nil
}

func once[T comparable](list []T, item T) []T {
	if slices.Contains(list, item) {
		return list
	}
	return append(list, item)
}

// isVirtual reports whether a Location says it is virtual: its physical type is HL7's vi. Otherwise
// it is physical.
func isVirtual(location *fhir.Location) bool {
	if location.PhysicalType == nil {
		return false
	}
	return slices.ContainsFunc(location.PhysicalType.Coding, func(c fhir.Coding) bool {
		return deref(c.System) == locationPhysicalType && deref(c.Code) == "vi"
	})
}

// extensionValue is the value of the first extension under url that carries the value it is read
// for, or "".
func extensionValue[T ~string](slot *fhir.Slot, url string, read func(fhir.Extension) T) T {
	for _, e := range slot.Extension {
		if deref(e.URL) != url {
			continue
		}
		if value := read(e); value != "" {
			return value
		}
	}
	return ""
}

// The pharmacy view reads these: the category every pharmacy's HealthcareService carries, haau3's
// Part D Listing extension, NDH's Network Reference extension, the NPI's identifier system and NUCC's
// provider taxonomy.
const (
	serviceCategory     = "http://terminology.hl7.org/CodeSystem/ndh-healthcare-service-category"
	partDListingURL     = "https://fhir.haau3.com/platform/StructureDefinition/part-d-listing"
	networkReferenceURL = "http://hl7.org/fhir/us/ndh/StructureDefinition/base-ext-network-reference"
	npiSystem           = "http://hl7.org/fhir/sid/us-npi"
	nuccTaxonomy        = "http://nucc.org/provider-taxonomy"
)

// PartDNetworkKind is the kind of one of a Medicare Part D plan's networks, one for each kind of
// pharmacy CMS's Part D files flag. "" is a network that is not a Part D plan's.
type PartDNetworkKind string

const (
	// PartDRetail is a plan's retail pharmacies.
	PartDRetail PartDNetworkKind = "retail"
	// PartDMailOrder is a plan's mail order pharmacies.
	PartDMailOrder PartDNetworkKind = "mail-order"
	// PartDPreferredRetail is a plan's preferred retail pharmacies.
	PartDPreferredRetail PartDNetworkKind = "preferred-retail"
	// PartDPreferredMailOrder is a plan's preferred mail order pharmacies.
	PartDPreferredMailOrder PartDNetworkKind = "preferred-mail-order"
)

// partDNetworkID is a Part D network's id, as the API documents it: Organization-part-d-, the plan's
// id as InsurancePlan serves it (H2406-013-000), a dash and the kind.
var partDNetworkID = regexp.MustCompile(`^Organization-part-d-([A-Z][0-9]{4}-[0-9]{3}-[0-9]{3})-(retail|mail-order|preferred-retail|preferred-mail-order)$`)

// typedTarget is a reference's target type and id, when it names an entry by a RESTful address,
// relative or absolute, with or without a version.
var typedTarget = regexp.MustCompile(`(?:^|/)([A-Z][A-Za-z]+)/([A-Za-z0-9\-.]{1,64})(?:/_history/[A-Za-z0-9\-.]{1,64})?$`)

// PartDListing is what Medicare Part D says of a pharmacy, from haau3's Part D Listing extension,
// each value as the API served it.
type PartDListing struct {
	// Listed says whether any Medicare Part D plan's pharmacy list names the pharmacy.
	Listed bool `json:"listed"`
	// AsOf is the month CMS's Part D file covers, as a FHIR date: 2026-11.
	AsOf string `json:"asOf"`
	// ContractYear is the year that file's plans are for, as a FHIR date: 2027. From October it is
	// the coming year.
	ContractYear string `json:"contractYear"`
}

// PharmacyNetwork is a network that lists a pharmacy, from NDH's Network Reference extension on its
// HealthcareService.
type PharmacyNetwork struct {
	// ID is the network's Organization id: Organization-part-d-H2406-013-000-retail.
	ID string `json:"id"`
	// Name is the network's name, as the reference's display gives it, or "".
	Name string `json:"name,omitempty"`
	// Plan is the Part D plan's id (H2406-013-000), read from a Part D network's id; "" for any other
	// network.
	Plan string `json:"plan,omitempty"`
	// Kind is the Part D network's kind, read from its id; "" for any other network.
	Kind PartDNetworkKind `json:"kind,omitempty"`
}

// PharmacyView is one matched HealthcareService of a search page, a pharmacy on a pharmacy search:
// the plain values a row shows, read from it and from the Organization and store the page holds for
// it, what Medicare Part D says of it, and the three FHIR resources as the API served them. A string
// value is "" when there is none. The resources are the page's own; nothing is copied or replaced.
type PharmacyView struct {
	// NPI is the Organization's identifier in http://hl7.org/fhir/sid/us-npi.
	NPI string `json:"npi,omitempty"`
	// Name is the service's name, or else the Organization's.
	Name string `json:"name,omitempty"`
	// Address is the first of its Locations' addresses, the store's, or else the Organization's
	// first; nil when there is none.
	Address *fhir.Address `json:"address,omitempty"`
	// Phone is the first phone number of the service, then of its Locations, then of its
	// Organization.
	Phone string `json:"phone,omitempty"`
	// Active says whether the service is active, as it says; a pharmacy deactivated in NPPES is
	// false. Nil when it says nothing.
	Active *bool `json:"active,omitempty"`
	// Specialties is the service's codes in NUCC's provider taxonomy
	// (http://nucc.org/provider-taxonomy): its kinds of pharmacy.
	Specialties []fhir.Coding `json:"specialties"`
	// PartD is what Medicare Part D says of it, from haau3's Part D Listing extension. Nil means not
	// known, never not listed: the API could not read Part D's files, and says so in the page's
	// OperationOutcome (Outcomes), or the service is not a pharmacy.
	PartD *PartDListing `json:"partD,omitempty"`
	// Networks is the networks that list it, each once, from NDH's Network Reference extension. On a
	// pharmacy search narrowed by network, each of that Part D plan's networks that lists it, one to
	// four.
	Networks []PharmacyNetwork `json:"networks"`
	// Preferred says whether the plan prefers it: true when one of its Part D networks is
	// preferred-retail or preferred-mail-order, false when Part D networks are named and none is, and
	// nil when none is named, as on a search not narrowed by network.
	Preferred *bool `json:"preferred,omitempty"`
	// Service is the matched HealthcareService.
	Service *fhir.HealthcareService `json:"service"`
	// Organization is the Organization that provides it, which holds the NPI, or nil.
	Organization *fhir.Organization `json:"organization,omitempty"`
	// Locations is its Locations, the pharmacy's store, each once, in the order the service names
	// them.
	Locations []*fhir.Location `json:"locations"`
}

// PharmacyViews is each HealthcareService a search page matched, in page order, as a pharmacy's row,
// with no request. Search with SearchHealthcareServiceWithIncludes so the page holds each pharmacy's
// Organization and store, and page with Pages. References resolve by FHIR's rules for a Bundle, as
// Resolve does.
//
// It returns an *Error of KindNotSent when a pharmacy (category pharm) names an Organization or
// Location the page does not hold on a pharmacy search that did not ask for its include, which means
// the page was searched without its includes (the page's self link says what was asked; a page
// without one is read as a search that asked for nothing); when the page holds it but not where
// FHIR's rules for a Bundle find it from the reference; and when two entries could each be the one a
// reference names. Anything else is left out: a resource of another type than its element allows,
// one a search asked for and the page still lacks, and whatever a service that is not a pharmacy, or
// a page from the directory's own search, names and the page does not hold.
//
//	page, err := client.SearchHealthcareServiceWithIncludes(ctx, haau3.SearchHealthcareServiceWithIncludesParams{
//		ServiceCategory:           new("pharm"),
//		Network:                   new("Organization-part-d-H2406-013-000-retail"),
//		LocationAddressPostalcode: new("33131"),
//		Active:                    new(true),
//	})
//	if err != nil {
//		return err
//	}
//	pharmacies, err := haau3.PharmacyViews(page)
//	if err != nil {
//		return err
//	}
//	for _, pharmacy := range pharmacies {
//		fmt.Println(pharmacy.Name, pharmacy.NPI, pharmacy.Phone)
//	}
func PharmacyViews(page *fhir.Bundle) ([]PharmacyView, error) {
	run := searchRunOf(page)
	views := []PharmacyView{}
	for _, service := range Matches[*fhir.HealthcareService](page) {
		pharmacy := isPharmacy(service)
		found, err := reachFor(page, run, service.ProvidedBy, service, "Organization", pharmacy)
		if err != nil {
			return nil, err
		}
		organization, _ := found.(*fhir.Organization)
		locations := []*fhir.Location{}
		for i := range service.Location {
			found, err := reachFor(page, run, &service.Location[i], service, "Location", pharmacy)
			if err != nil {
				return nil, err
			}
			if location, ok := found.(*fhir.Location); ok {
				locations = once(locations, location)
			}
		}
		networks := networksOf(service)
		views = append(views, PharmacyView{
			NPI:          npiOf(organization),
			Name:         firstText(service.Name, organizationName(organization)),
			Address:      pharmacyAddress(locations, organization),
			Phone:        phoneOf(service, locations, organization),
			Active:       service.Active,
			Specialties:  specialtiesOf(service),
			PartD:        partDListingOf(service),
			Networks:     networks,
			Preferred:    preferredOf(networks),
			Service:      service,
			Organization: organization,
			Locations:    locations,
		})
	}
	return views, nil
}

// Outcomes is a search page's own OperationOutcomes, in page order, with no request: each entry whose
// search mode is "outcome", the way a FHIR search says something about the search itself rather than
// a match. Empty when there is none; Matches never includes them. A pharmacy search answers one when
// a Part D plan lists no pharmacy of the network's kind (information, with no matches), and when the
// API could not read Medicare Part D's files (warning, and no pharmacy carries its Part D listing).
//
//	for _, outcome := range haau3.Outcomes(page) {
//		for _, issue := range outcome.Issue {
//			if issue.Details != nil && issue.Details.Text != nil {
//				fmt.Println(*issue.Severity, *issue.Details.Text)
//			}
//		}
//	}
func Outcomes(page *fhir.Bundle) []*fhir.OperationOutcome {
	found := []*fhir.OperationOutcome{}
	if page == nil {
		return found
	}
	for _, entry := range page.Entry {
		if entry.Search == nil || deref(entry.Search.Mode) != "outcome" {
			continue
		}
		if outcome, ok := entry.Resource.(*fhir.OperationOutcome); ok && outcome != nil {
			found = append(found, outcome)
		}
	}
	return found
}

// SearchHealthcareServiceWithIncludes is SearchHealthcareService sending both includes a pharmacy
// search serves: each pharmacy's Organization (its NPI) and its store's Location (its address), so
// PharmacyViews finds them in the page. It sends nothing else. The API offers includes on a pharmacy
// search only, one that sends ServiceCategory pharm or a NUCC pharmacy Specialty, and refuses them on
// the directory's own search with a 400. Its parameters are the HealthcareService search's, less
// the includes (to send your own, call SearchHealthcareService) and less Summary, which the API does
// not combine with an include: to count matches, call SearchHealthcareService with Summary "count".
func (c *Client) SearchHealthcareServiceWithIncludes(ctx context.Context, params SearchHealthcareServiceWithIncludesParams, opts ...Option) (*fhir.Bundle, error) {
	return c.SearchHealthcareService(ctx, params.search(includes.HealthcareService), opts...)
}

// searchRun is what a page's self link, FHIR's record of the search that made it, says: whether it
// was a pharmacy search, and the includes it asked for.
type searchRun struct {
	pharmacy bool
	includes []string
}

// searchRunOf is the search that made the page, from its self link; nil when it has none that is a
// URL.
func searchRunOf(page *fhir.Bundle) *searchRun {
	if page == nil {
		return nil
	}
	i := slices.IndexFunc(page.Link, func(link fhir.BundleLink) bool { return deref(link.Relation) == "self" })
	if i < 0 || page.Link[i].URL == nil {
		return nil
	}
	parsed, err := url.Parse(*page.Link[i].URL)
	if err != nil {
		return nil
	}
	// A port out of range is no URL a URL parser reads.
	if port := parsed.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n > 65535 {
			return nil
		}
	}
	query := parsed.Query()
	run := &searchRun{pharmacy: query.Has("service-category") || query.Has("specialty")}
	for _, value := range query["_include"] {
		run.includes = append(run.includes, strings.Split(value, ",")...)
	}
	return run
}

// isPharmacy reports whether a HealthcareService says it is a pharmacy: category pharm, as the API
// serves every pharmacy.
func isPharmacy(service *fhir.HealthcareService) bool {
	return slices.ContainsFunc(service.Category, func(concept fhir.CodeableConcept) bool {
		return slices.ContainsFunc(concept.Coding, func(c fhir.Coding) bool {
			return deref(c.System) == serviceCategory && deref(c.Code) == "pharm"
		})
	})
}

// namesAnEntryOf reports whether a reference names an entry of resourceType by its address, which a
// search's include brings: not #id, not an identifier alone, not an entry of another type. A target
// whose type cannot be read from its address, such as urn:uuid:, counts.
func namesAnEntryOf(reference *fhir.Reference, resourceType string) bool {
	target := referenceTarget(reference)
	if strings.TrimSpace(target) == "" || strings.HasPrefix(target, "#") {
		return false
	}
	named := typedTarget.FindStringSubmatch(target)
	return named == nil || named[1] == resourceType
}

// holdsAnywhere reports whether the page holds a resource of resourceType with the id a reference
// names, at any address.
func holdsAnywhere(page *fhir.Bundle, reference *fhir.Reference, resourceType string) bool {
	named := typedTarget.FindStringSubmatch(referenceTarget(reference))
	if named == nil {
		return false
	}
	return slices.ContainsFunc(page.Entry, func(entry fhir.BundleEntry) bool {
		return !isNilResource(entry.Resource) && entry.Resource.ResourceType() == resourceType && idOf(entry.Resource) == named[2]
	})
}

// reachFor is the resource a pharmacy names, of resourceType, or nil. When a pharmacy names one the
// page holds no entry for, and the search that made the page was a pharmacy search that did not ask
// for its include (or the page does not say what search made it), the page was searched without its
// includes, and that is an error naming the fix. A page that holds the resource where FHIR's rules
// for a Bundle do not resolve the reference is an error saying so. Anything else is left out.
func reachFor(page *fhir.Bundle, run *searchRun, reference *fhir.Reference, service *fhir.HealthcareService, resourceType string, pharmacy bool) (fhir.Resource, error) {
	found, err := follow(page, reference, service)
	if err != nil {
		return nil, err
	}
	if found == nil && pharmacy && (run == nil || run.pharmacy) && namesAnEntryOf(reference, resourceType) {
		named := "an Organization"
		include := "HealthcareService:organization"
		if resourceType == "Location" {
			named, include = "a Location", "HealthcareService:location"
		}
		if holdsAnywhere(page, reference, resourceType) {
			return nil, notSent("A pharmacy in this page names " + named + " the page holds, but not where FHIR's rules for a " +
				"Bundle find it from the reference: each entry needs its full URL, on the same base as the entry that names " +
				"it, and the version a reference names, as the API serves them. Resolve follows the same rules.")
		}
		if run == nil || !slices.Contains(run.includes, include) {
			return nil, notSent("A pharmacy in this page names " + named + " the page does not hold. A pharmacy search with " +
				"its includes holds each pharmacy's Organization and store: search with SearchHealthcareServiceWithIncludes, " +
				"or send _include=HealthcareService:organization and _include=HealthcareService:location.")
		}
	}
	if found == nil || found.ResourceType() != resourceType {
		return nil, nil
	}
	return found, nil
}

// text is a string with something in it besides spaces, as served, or "".
func text(s *string) string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return ""
	}
	return *s
}

// firstText is the first of the strings with something in it, or "".
func firstText(values ...*string) string {
	for _, value := range values {
		if t := text(value); t != "" {
			return t
		}
	}
	return ""
}

func organizationName(organization *fhir.Organization) *string {
	if organization == nil {
		return nil
	}
	return organization.Name
}

// npiOf is the Organization's identifier in the NPI system with something in it, or "".
func npiOf(organization *fhir.Organization) string {
	if organization == nil {
		return ""
	}
	for _, identifier := range organization.Identifier {
		if deref(identifier.System) == npiSystem {
			if value := text(identifier.Value); value != "" {
				return value
			}
		}
	}
	return ""
}

// pharmacyAddress is the first of the Locations' addresses with something in it, or else the
// Organization's first, or nil.
func pharmacyAddress(locations []*fhir.Location, organization *fhir.Organization) *fhir.Address {
	for _, location := range locations {
		if location.Address != nil && !reflect.ValueOf(*location.Address).IsZero() {
			return location.Address
		}
	}
	if organization != nil {
		for i := range organization.Address {
			if !reflect.ValueOf(organization.Address[i]).IsZero() {
				return &organization.Address[i]
			}
		}
	}
	return nil
}

// phoneOf is the first phone number of the service, then of its Locations, then of its
// Organization, or "".
func phoneOf(service *fhir.HealthcareService, locations []*fhir.Location, organization *fhir.Organization) string {
	telecoms := [][]fhir.ContactPoint{service.Telecom}
	for _, location := range locations {
		telecoms = append(telecoms, location.Telecom)
	}
	if organization != nil {
		telecoms = append(telecoms, organization.Telecom)
	}
	for _, telecom := range telecoms {
		for _, point := range telecom {
			if deref(point.System) == "phone" {
				if value := text(point.Value); value != "" {
					return value
				}
			}
		}
	}
	return ""
}

// specialtiesOf is the service's codings in NUCC's provider taxonomy, in order.
func specialtiesOf(service *fhir.HealthcareService) []fhir.Coding {
	found := []fhir.Coding{}
	for _, concept := range service.Specialty {
		for _, coding := range concept.Coding {
			if deref(coding.System) == nuccTaxonomy {
				found = append(found, coding)
			}
		}
	}
	return found
}

// partDListingOf is the Part D Listing's three parts, from the first of its extensions that carries
// all three, or nil.
func partDListingOf(service *fhir.HealthcareService) *PartDListing {
	for _, extension := range service.Extension {
		if deref(extension.URL) != partDListingURL {
			continue
		}
		// Each part is the first sub-extension of its url; a later one of the same url is not read.
		first := func(url string) *fhir.Extension {
			i := slices.IndexFunc(extension.Extension, func(part fhir.Extension) bool { return deref(part.URL) == url })
			if i < 0 {
				return nil
			}
			return &extension.Extension[i]
		}
		var listed *bool
		var asOf, contractYear string
		if part := first("listed"); part != nil {
			listed = part.ValueBoolean
		}
		if part := first("asOf"); part != nil {
			asOf = text(part.ValueDate)
		}
		if part := first("contractYear"); part != nil {
			contractYear = text(part.ValueDate)
		}
		if listed != nil && asOf != "" && contractYear != "" {
			return &PartDListing{Listed: *listed, AsOf: asOf, ContractYear: contractYear}
		}
	}
	return nil
}

// networksOf is the networks a service's Network References name, each once, a later reference
// giving a name the first lacked; a reference naming no Organization by id is left out.
func networksOf(service *fhir.HealthcareService) []PharmacyNetwork {
	networks := []PharmacyNetwork{}
	for _, extension := range service.Extension {
		if deref(extension.URL) != networkReferenceURL || extension.ValueReference == nil {
			continue
		}
		named := typedTarget.FindStringSubmatch(referenceTarget(extension.ValueReference))
		if named == nil || named[1] != "Organization" {
			continue
		}
		id, name := named[2], text(extension.ValueReference.Display)
		if i := slices.IndexFunc(networks, func(n PharmacyNetwork) bool { return n.ID == id }); i >= 0 {
			if networks[i].Name == "" {
				networks[i].Name = name
			}
			continue
		}
		network := PharmacyNetwork{ID: id, Name: name}
		if partD := partDNetworkID.FindStringSubmatch(id); partD != nil {
			network.Plan, network.Kind = partD[1], PartDNetworkKind(partD[2])
		}
		networks = append(networks, network)
	}
	return networks
}

// preferredOf is whether a plan prefers the pharmacy, from the kinds of its Part D networks, or nil
// when none is named.
func preferredOf(networks []PharmacyNetwork) *bool {
	named, preferred := false, false
	for _, network := range networks {
		if network.Kind == "" {
			continue
		}
		named = true
		if network.Kind == PartDPreferredRetail || network.Kind == PartDPreferredMailOrder {
			preferred = true
		}
	}
	if !named {
		return nil
	}
	return &preferred
}

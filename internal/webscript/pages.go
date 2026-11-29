package webscript

// errPageGone is the failure for a handle this conversation no longer holds. It is
// not a reason to fetch again silently: the caller named a page that is not here.
func errPageGone() *Failure {
	return &Failure{
		Stage:   StageOperation,
		Code:    CodeUnknownRef,
		Message: "that page handle is unknown or no longer kept for this conversation; open the address again with page.open",
	}
}

// errStaleRef refuses a reference from an earlier observation of the same address.
func errStaleRef() *Failure {
	return &Failure{
		Stage:   StageOperation,
		Code:    CodeStaleRef,
		Message: "that reference came from an earlier observation of this page and the page has been fetched again since; ask for the links or tables again and use the new references",
	}
}

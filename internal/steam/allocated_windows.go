package steam

// dirAllocation: NTFS allocates preallocated files up front, so allocation
// says nothing about the progress; the rate from the content log is used.
func dirAllocation(string) (apparent, allocated int64, ok bool) { return 0, 0, false }

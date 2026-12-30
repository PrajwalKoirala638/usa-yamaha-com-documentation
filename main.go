package main // executable program

import ( // standard library only
	"bufio"         // peek at the first bytes of a download
	"encoding/json" // parse the API responses
	"fmt"           // build URLs and errors
	"io"            // stream downloads to disk
	"log/slog"      // leveled logging
	"net/http"      // HTTP client
	"os"            // files and folders
	"path/filepath" // safe path handling
	"regexp"        // pattern matching
	"strings"       // string helpers
	"time"          // timeouts
) // end of imports

const ( // fixed settings
	searchAddressTemplate   = "https://yamaha.search.zetacx.net/api/search/assets?limit=%d&offset=%d&orderBy=2&nl=0&c=productsCategoryGroupName%%2CproductsCategoryName%%2CrepresentProduct&downloadType=%s&lang=en&publicationId=152&customerType=C" // search endpoint
	downloadAddressTemplate = "https://data.yamaha.com/download/files/%s/"                                                                                                                                                                            // download endpoint
	outputFolder            = "PDFs"                                                                                                                                                                                                                  // output folder
	siteAddress             = "https://usa.yamaha.com"                                                                                                                                                                                                // base for relative links (assumed)
	maximumAttempts         = 3                                                                                                                                                                                                                       // tries per request
	pageSize                = 100                                                                                                                                                                                                                     // assets requested per page
) // end of constants

var ( // shared values
	httpClient           = &http.Client{Timeout: 2 * time.Hour}           // client that cannot hang forever
	disallowedCharacters = regexp.MustCompile(`[^a-z0-9]+`)               // any run of disallowed characters, including underscores
	downloadLinkPattern  = regexp.MustCompile(`/download/files/([0-9]+)`) // file ID inside a download link
	numericPattern       = regexp.MustCompile(`^[0-9]+$`)                 // a purely numeric ID
) // end of variables

func main() { // program entry point
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))) // debug logs to console
	if failure := os.MkdirAll(outputFolder, 0o755); failure != nil {                                        // create the folder if missing
		slog.Error("cannot create folder", "folder", outputFolder, "error", failure) // report the failure
		os.Exit(1)                                                                   // nothing can be saved
	} // end of folder check
	processedIdentifiers := map[string]bool{}                                // IDs already handled in this run
	failureMessages := []string{}                                            // every failure, repeated at the end
	for _, downloadType := range []string{"1916296", "1916287", "1916289"} { // manuals, brochures, data
		listedIdentifiers := map[string]bool{} // IDs returned by this list
		for pageOffset := 0; ; {               // walk through every page
			assets, totalResults, failure := fetchResultsPage(downloadType, pageOffset) // get one page
			if failure != nil {                                                         // the request failed
				slog.Error("page failed", "type", downloadType, "offset", pageOffset, "error", failure)                                 // report it
				failureMessages = append(failureMessages, fmt.Sprintf("page type=%s offset=%d: %v", downloadType, pageOffset, failure)) // remember it
				break                                                                                                                   // go to the next type
			} // end of error check
			newIdentifierCount := 0        // new IDs found on this page
			for _, asset := range assets { // handle each asset
				fileIdentifier := findFileIdentifier(asset)                     // locate its file ID
				address := fmt.Sprintf(downloadAddressTemplate, fileIdentifier) // normal download address
				if fileIdentifier == "" {                                       // record has no file ID
					link := fmt.Sprint(asset["assetUrl"])                  // where the record points
					if !strings.HasSuffix(strings.ToLower(link), ".pdf") { // web page or other file
						slog.Info("skip, not a PDF link", "name", asset["assetName"], "link", link) // not an error
						continue                                                                    // next asset
					} // end of link type check
					if strings.HasPrefix(link, "/") { // relative link
						link = siteAddress + link // make it complete
					} // end of relative check
					address = link                                                          // download the link itself
					fileIdentifier = "link_" + sanitizeFileName(fmt.Sprint(asset["tcmId"])) // identifier from the record
				} // end of ID check
				if !listedIdentifiers[fileIdentifier] { // first time in this list
					listedIdentifiers[fileIdentifier] = true // remember it
					newIdentifierCount++                     // this page made progress
				} // end of list check
				if processedIdentifiers[fileIdentifier] { // same file listed twice
					slog.Debug("duplicate in this run", "id", fileIdentifier) // note it
					continue                                                  // next asset
				} // end of duplicate check
				processedIdentifiers[fileIdentifier] = true                                 // remember the ID
				if failure := downloadPDF(fileIdentifier, address, asset); failure != nil { // fetch and save it
					slog.Error("download failed", "id", fileIdentifier, "error", failure)                   // report it
					failureMessages = append(failureMessages, fmt.Sprintf("file %s: %v", address, failure)) // remember it
				} // end of download check
			} // end of asset loop
			pageOffset += len(assets)                                  // move past this page
			if newIdentifierCount == 0 || pageOffset >= totalResults { // no progress or no more results
				break // this type is done
			} // end of stop check
		} // end of page loop
	} // end of type loop
	for _, message := range failureMessages { // list the failures together
		slog.Error("failed", "detail", message) // one line each
	} // end of failure list
	slog.Info("finished", "unique_ids", len(processedIdentifiers), "failures", len(failureMessages)) // summary
	if len(failureMessages) > 0 || len(processedIdentifiers) == 0 {                                  // something went wrong
		os.Exit(1) // signal it to the shell
	} // end of exit check
} // end of main

func requestAddress(address string) (*http.Response, error) { // GET with retries that rejects bad statuses
	var lastFailure error                                     // most recent problem
	for attempt := 1; attempt <= maximumAttempts; attempt++ { // try a few times
		slog.Debug("GET", "url", address, "attempt", attempt) // log every request
		response, failure := httpClient.Get(address)          // send it
		if failure != nil {                                   // network problem
			lastFailure = failure // remember it
		} else { // the server answered
			slog.Debug("response", "status", response.Status, "type", response.Header.Get("Content-Type"), "bytes", response.ContentLength) // log the reply
			if response.StatusCode == http.StatusOK {                                                                                       // success
				return response, nil // caller closes the body
			} // end of success check
			response.Body.Close()                                                               // release the connection
			lastFailure = fmt.Errorf("bad status %s", response.Status)                          // remember the status
			if response.StatusCode < 500 && response.StatusCode != http.StatusTooManyRequests { // retrying will not help
				break // give up now
			} // end of permanent check
		} // end of answer check
		if attempt < maximumAttempts { // another try is left
			time.Sleep(time.Duration(attempt) * 2 * time.Second) // wait a little longer each time
		} // end of wait check
	} // end of attempts
	return nil, lastFailure // report the last problem
} // end of requestAddress

func fetchResultsPage(downloadType string, pageOffset int) ([]map[string]any, int, error) { // read one page of results
	response, failure := requestAddress(fmt.Sprintf(searchAddressTemplate, pageSize, pageOffset, downloadType)) // call the API
	if failure != nil {                                                                                         // request failed
		return nil, 0, failure // pass it on
	} // end of error check
	defer response.Body.Close() // close when done
	var page struct {           // only the fields we need
		Assets []map[string]any `json:"assetsList"`       // records with unknown fields
		Total  int              `json:"numberOfSearches"` // total result count
	} // end of struct
	decoder := json.NewDecoder(response.Body)             // read JSON from the body
	decoder.UseNumber()                                   // keep IDs exact
	if failure := decoder.Decode(&page); failure != nil { // parse it
		return nil, 0, failure // pass on parse errors
	} // end of parse check
	slog.Info("page", "type", downloadType, "offset", pageOffset, "count", len(page.Assets), "total", page.Total) // progress
	if len(page.Assets) > 0 {                                                                                     // there is a record to show
		slog.Debug("sample asset", "asset", page.Assets[0]) // reveals the real field names
	} // end of sample check
	return page.Assets, page.Total, nil // hand back the page
} // end of fetchPage

func findDownloadLinkIdentifier(value any) string { // search all nested values for a download link
	switch typedValue := value.(type) { // decide by JSON type
	case string: // text value
		if match := downloadLinkPattern.FindStringSubmatch(typedValue); match != nil { // it contains a link
			return match[1] // the ID part
		} // end of match check
	case map[string]any: // object
		for _, childValue := range typedValue { // check each field
			if fileIdentifier := findDownloadLinkIdentifier(childValue); fileIdentifier != "" { // found deeper down
				return fileIdentifier // pass it up
			} // end of found check
		} // end of field loop
	case []any: // array
		for _, childValue := range typedValue { // check each element
			if fileIdentifier := findDownloadLinkIdentifier(childValue); fileIdentifier != "" { // found deeper down
				return fileIdentifier // pass it up
			} // end of found check
		} // end of element loop
	} // end of switch
	return "" // nothing found
} // end of findLink

func findFileIdentifier(asset map[string]any) string { // get the file ID of an asset
	if fileIdentifier := findDownloadLinkIdentifier(asset); fileIdentifier != "" { // a real link is the most reliable
		return fileIdentifier // use it
	} // end of link check
	for _, key := range []string{"fileId", "assetId", "assetsId", "id"} { // likely field names (assumed)
		if fileIdentifier := fmt.Sprint(asset[key]); numericPattern.MatchString(fileIdentifier) { // numeric value present
			return fileIdentifier // use it
		} // end of number check
	} // end of key loop
	return "" // unknown layout
} // end of findID

func sanitizeFileName(text string) string { // make an allowed file name
	name := disallowedCharacters.ReplaceAllString(strings.ToLower(text), "_") // only a-z, 0-9 and single _
	if len(name) > 150 {                                                      // too long for some file systems
		name = name[:150] // shorten it
	} // end of length check
	return strings.Trim(name, "_") // no leading or trailing _
} // end of clean

func downloadPDF(fileIdentifier string, address string, asset map[string]any) error { // save one PDF unless we have it
	matches, failure := filepath.Glob(filepath.Join(outputFolder, "*_"+fileIdentifier+".pdf")) // titled files with this ID
	if failure != nil {                                                                        // bad pattern
		return failure // pass it on
	} // end of glob check
	untitledMatches, failure := filepath.Glob(filepath.Join(outputFolder, fileIdentifier+".pdf")) // untitled files with this ID
	if failure != nil {                                                                           // bad pattern
		return failure // pass it on
	} // end of glob check
	matches = append(matches, untitledMatches...) // combine both
	if len(matches) > 0 {                         // already downloaded
		slog.Debug("skip, already downloaded", "id", fileIdentifier, "file", matches[0]) // note it
		return nil                                                                       // nothing to do
	} // end of skip check
	response, failure := requestAddress(address) // request the file
	if failure != nil {                          // request failed
		return failure // pass it on
	} // end of error check
	defer response.Body.Close()                  // close when done
	bodyReader := bufio.NewReader(response.Body) // allow peeking
	signature, failure := bodyReader.Peek(5)     // first five bytes
	if failure != nil && failure != io.EOF {     // read failed
		return failure // pass it on
	} // end of read check
	if string(signature) != "%PDF-" { // the content is not a PDF
		slog.Info("skip, not a PDF", "id", fileIdentifier, "type", response.Header.Get("Content-Type")) // note it
		return nil                                                                                      // save nothing
	} // end of PDF check
	title := ""                                                              // readable part of the name
	for _, key := range []string{"title", "assetName", "fileName", "name"} { // likely title fields (assumed)
		if titleText, isText := asset[key].(string); isText && titleText != "" { // usable text
			title = sanitizeFileName(strings.TrimSuffix(strings.ToLower(titleText), ".pdf")) // sanitize without extension
			break                                                                            // first match wins
		} // end of text check
	} // end of title loop
	filePath := filepath.Join(outputFolder, fileIdentifier+".pdf") // default file name
	if title != "" {                                               // a title is available
		filePath = filepath.Join(outputFolder, title+"_"+fileIdentifier+".pdf") // ID keeps names unique
	} // end of title check
	temporaryPath := filepath.Join(outputFolder, fileIdentifier+"_part") // unfinished downloads go here
	outputFile, failure := os.Create(temporaryPath)                      // create or overwrite it
	if failure != nil {                                                  // cannot create
		return failure // pass it on
	} // end of create check
	defer os.Remove(temporaryPath)                           // clean up on failure (harmless after rename)
	bytesWritten, failure := io.Copy(outputFile, bodyReader) // stream to disk
	closeFailure := outputFile.Close()                       // flush and close
	if failure != nil {                                      // copy failed
		return failure // pass it on
	} // end of copy check
	if closeFailure != nil { // close failed
		return closeFailure // pass it on
	} // end of close check
	if failure := os.Rename(temporaryPath, filePath); failure != nil { // publish the complete file
		return failure // pass it on
	} // end of rename check
	slog.Info("saved", "file", filePath, "bytes", bytesWritten) // success
	return nil                                                  // no error
} // end of download

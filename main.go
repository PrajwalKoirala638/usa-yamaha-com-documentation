package main // executable program

import ( // standard library only
	"bufio"         // peek at the first bytes of a download
	"encoding/json" // parse the API responses
	"fmt"           // build URLs and errors
	"io"            // stream downloads to disk
	"log/slog"      // leveled logging
	"mime"          // read file names and types from headers      // leveled logging
	"net/http"      // HTTP client
	"os"            // files and folders
	"path/filepath" // safe path handling
	"regexp"        // pattern matching
	"strings"       // string helpers
	"time"          // timeouts
) // end of imports

const ( // fixed settings
	apiURL   = "https://yamaha.search.zetacx.net/api/search/assets?limit=%d&offset=%d&orderBy=2&nl=0&c=productsCategoryGroupName%%2CproductsCategoryName%%2CrepresentProduct&downloadType=%s&lang=en&publicationId=152&customerType=C" // search endpoint
	fileURL  = "https://data.yamaha.com/download/files/%s/"                                                                                                                                                                            // download endpoint
	folder   = "PDFs"                                                                                                                                                                                                                  // output folder
	pageSize = 100                                                                                                                                                                                                                     // assets requested per page
) // end of constants

var ( // shared values
	client  = &http.Client{Timeout: 2 * time.Hour}           // client that cannot hang forever
	badRun  = regexp.MustCompile(`[^a-z0-9]+`)               // any run of disallowed characters, including underscores
	linkID  = regexp.MustCompile(`/download/files/([0-9]+)`) // file ID inside a download link
	numeric = regexp.MustCompile(`^[0-9]+$`)                 // a purely numeric ID
) // end of variables

func main() { // program entry point
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))) // debug logs to console
	if err := os.MkdirAll(folder, 0o755); err != nil {                                                      // create the folder if missing
		slog.Error("cannot create folder", "folder", folder, "error", err) // report the failure
		os.Exit(1)                                                         // nothing can be saved
	} // end of folder check
	seen := map[string]bool{}                                                // IDs already handled in this run
	failed := 0                                                              // number of failures
	for _, downloadType := range []string{"1916296", "1916287", "1916289"} { // manuals, brochures, data
		listed := map[string]bool{} // IDs returned by this list
		for offset := 0; ; {        // walk through every page
			assets, total, err := fetchPage(downloadType, offset) // get one page
			if err != nil {                                       // the request failed
				slog.Error("page failed", "type", downloadType, "offset", offset, "error", err) // report it
				failed++                                                                        // count it
				break                                                                           // go to the next type
			} // end of error check
			fresh := 0                     // new IDs found on this page
			for _, asset := range assets { // handle each asset
				id := findID(asset) // locate its file ID
				if id == "" {       // no ID was found
					slog.Warn("no file ID in asset", "asset", asset) // show the record so it can be fixed
					failed++                                         // count it
					continue                                         // next asset
				} // end of ID check
				if !listed[id] { // first time in this list
					listed[id] = true // remember it
					fresh++           // this page made progress
				} // end of list check
				if seen[id] { // same file listed twice
					slog.Debug("duplicate in this run", "id", id) // note it
					continue                                      // next asset
				} // end of duplicate check
				seen[id] = true                             // remember the ID
				if err := download(id, asset); err != nil { // fetch and save it
					slog.Error("download failed", "id", id, "error", err) // report it
					failed++                                              // count it
				} // end of download check
			} // end of asset loop
			offset += len(assets)              // move past this page
			if fresh == 0 || offset >= total { // no progress or no more results
				break // this type is done
			} // end of stop check
		} // end of page loop
	} // end of type loop
	slog.Info("finished", "unique_ids", len(seen), "failures", failed) // summary
	if failed > 0 || len(seen) == 0 {                                  // something went wrong
		os.Exit(1) // signal it to the shell
	} // end of exit check
} // end of main

func get(url string) (*http.Response, error) { // GET that rejects bad statuses
	slog.Debug("GET", "url", url) // log every request
	res, err := client.Get(url)   // send it
	if err != nil {               // network problem
		return nil, err // pass it on
	} // end of error check
	slog.Debug("response", "status", res.Status, "type", res.Header.Get("Content-Type"), "bytes", res.ContentLength) // log the reply
	if res.StatusCode != http.StatusOK {                                                                             // not a success
		res.Body.Close()                                    // release the connection
		return nil, fmt.Errorf("bad status %s", res.Status) // report the status
	} // end of status check
	return res, nil // caller closes the body
} // end of get

func fetchPage(downloadType string, offset int) ([]map[string]any, int, error) { // read one page of results
	res, err := get(fmt.Sprintf(apiURL, pageSize, offset, downloadType)) // call the API
	if err != nil {                                                      // request failed
		return nil, 0, err // pass it on
	} // end of error check
	defer res.Body.Close() // close when done
	var page struct {      // only the fields we need
		Assets []map[string]any `json:"assetsList"`       // records with unknown fields
		Total  int              `json:"numberOfSearches"` // total result count
	} // end of struct
	decoder := json.NewDecoder(res.Body)          // read JSON from the body
	decoder.UseNumber()                           // keep IDs exact
	if err := decoder.Decode(&page); err != nil { // parse it
		return nil, 0, err // pass on parse errors
	} // end of parse check
	slog.Info("page", "type", downloadType, "offset", offset, "count", len(page.Assets), "total", page.Total) // progress
	if len(page.Assets) > 0 {                                                                                 // there is a record to show
		slog.Debug("sample asset", "asset", page.Assets[0]) // reveals the real field names
	} // end of sample check
	return page.Assets, page.Total, nil // hand back the page
} // end of fetchPage

func findLink(value any) string { // search all nested values for a download link
	switch v := value.(type) { // decide by JSON type
	case string: // text value
		if m := linkID.FindStringSubmatch(v); m != nil { // it contains a link
			return m[1] // the ID part
		} // end of match check
	case map[string]any: // object
		for _, child := range v { // check each field
			if id := findLink(child); id != "" { // found deeper down
				return id // pass it up
			} // end of found check
		} // end of field loop
	case []any: // array
		for _, child := range v { // check each element
			if id := findLink(child); id != "" { // found deeper down
				return id // pass it up
			} // end of found check
		} // end of element loop
	} // end of switch
	return "" // nothing found
} // end of findLink

func findID(asset map[string]any) string { // get the file ID of an asset
	if id := findLink(asset); id != "" { // a real link is the most reliable
		return id // use it
	} // end of link check
	for _, key := range []string{"fileId", "assetId", "assetsId", "id"} { // likely field names (assumed)
		if id := fmt.Sprint(asset[key]); numeric.MatchString(id) { // numeric value present
			return id // use it
		} // end of number check
	} // end of key loop
	return "" // unknown layout
} // end of findID

func clean(text string) string { // make an allowed file name
	name := badRun.ReplaceAllString(strings.ToLower(text), "_") // only a-z, 0-9 and single _
	if len(name) > 150 {                                        // too long for some file systems
		name = name[:150] // shorten it
	} // end of length check
	return strings.Trim(name, "_") // no leading or trailing _
} // end of clean

func extension(header http.Header, magic string) string { // choose a file extension
	if magic == "%PDF-" { // PDF signature
		return "pdf" // certain
	} // end of PDF check
	if _, params, err := mime.ParseMediaType(header.Get("Content-Disposition")); err == nil { // server sent a file name
		if ext := clean(strings.TrimPrefix(filepath.Ext(params["filename"]), ".")); ext != "" { // it has an extension
			return ext // use it
		} // end of extension check
	} // end of header check
	if strings.HasPrefix(magic, "PK") { // ZIP signature
		return "zip" // archive
	} // end of ZIP check
	if types, err := mime.ExtensionsByType(header.Get("Content-Type")); err == nil && len(types) > 0 { // known content type
		return clean(types[0]) // drop the dot
	} // end of type check
	return "bin" // unknown type
} // end of extension

func download(id string, asset map[string]any) error { // save one file unless we have it
	matches, err := filepath.Glob(filepath.Join(folder, "*_"+id+".*")) // titled files with this ID
	if err != nil {                                                    // bad pattern
		return err // pass it on
	} // end of glob check
	plain, err := filepath.Glob(filepath.Join(folder, id+".*")) // untitled files with this ID
	if err != nil {                                             // bad pattern
		return err // pass it on
	} // end of glob check
	matches = append(matches, plain...) // combine both
	if len(matches) > 0 {               // already downloaded
		slog.Debug("skip, already downloaded", "id", id, "file", matches[0]) // note it
		return nil                                                           // nothing to do
	} // end of skip check
	res, err := get(fmt.Sprintf(fileURL, id)) // request the file
	if err != nil {                           // request failed
		return err // pass it on
	} // end of error check
	defer res.Body.Close()            // close when done
	body := bufio.NewReader(res.Body) // allow peeking
	magic, err := body.Peek(5)        // first five bytes
	if err != nil && err != io.EOF {  // read failed
		return err // pass it on
	} // end of read check
	ext := extension(res.Header, string(magic))                              // pick the file type
	title := ""                                                              // readable part of the name
	for _, key := range []string{"title", "assetName", "fileName", "name"} { // likely title fields (assumed)
		if s, ok := asset[key].(string); ok && s != "" { // usable text
			title = clean(strings.TrimSuffix(strings.ToLower(s), "."+ext)) // sanitize without extension
			break                                                          // first match wins
		} // end of text check
	} // end of title loop
	path := filepath.Join(folder, id+"."+ext) // default file name
	if title != "" {                          // a title is available
		path = filepath.Join(folder, title+"_"+id+"."+ext) // ID keeps names unique
	} // end of title check
	temp := filepath.Join(folder, id+"_part") // unfinished downloads go here
	out, err := os.Create(temp)               // create or overwrite it
	if err != nil {                           // cannot create
		return err // pass it on
	} // end of create check
	defer os.Remove(temp)           // clean up on failure (harmless after rename)
	size, err := io.Copy(out, body) // stream to disk
	closeErr := out.Close()         // flush and close
	if err != nil {                 // copy failed
		return err // pass it on
	} // end of copy check
	if closeErr != nil { // close failed
		return closeErr // pass it on
	} // end of close check
	if err := os.Rename(temp, path); err != nil { // publish the complete file
		return err // pass it on
	} // end of rename check
	slog.Info("saved", "file", path, "bytes", size) // success
	return nil                                      // no error
} // end of download

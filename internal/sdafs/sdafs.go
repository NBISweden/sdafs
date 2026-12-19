package sdafs

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/publicsuffix"

	"github.com/NBISweden/sdafs/internal/httpreader"

	"github.com/neicnordic/crypt4gh/keys"
	"github.com/neicnordic/crypt4gh/streaming"
	"gopkg.in/ini.v1"
)

// sda-cli version we pretend to be
const sdaCliVersion = "0.3.0"

const connectionCheckDelay = 1 * time.Second

// uid to use for owner if we can't detect it, used for providing inode
// uid info and access checks
const fallbackUid = 0

// gid to use as group if we can't detect it, used for providing inode
// gid info
const fallbackGid = 0

// SDAfs is the main structure to keep track of our SDA connection
type SDAfs struct {
	conf *Conf

	// datasets will be loaded at start to the datasets we have access to
	// we don't try to pick up on new access grants made available after load
	datasets []string

	// loading keeps track of datasets *currently* being fetched, the channel
	// is closed when the fetch is done
	loading map[string]chan struct{}

	// publicC4GHkey is the key we to present for reencryption
	publicC4GHkey string
	// privateC4GHkey is our counterpart to publicC4GHkey
	privateC4GHkey [32]byte

	// token is the access token we present for authentication
	token string

	// Owner is the user id we present as owner
	Owner uint32
	// Group is the group id we present as group
	Group uint32

	// DirPerms is the permissions we present on "directories" (which are purely
	// virtual constructs)
	DirPerms os.FileMode

	// FilePerms is the permissions we present on files (objects)
	FilePerms os.FileMode

	// inodes is used to keep track of the filesystem view we offer
	inodes map[InodeID]*inode
	// nextInode is the next inode number to be used
	nextInode InodeID

	// startTime keeps track of when we started and use that as time stamp when
	// nothing better is offered
	startTime time.Time

	// client contains the http.Client pointer that we use
	client *http.Client

	// maplock is used to achieve synchronized execution, mainly for inodes
	// map but we also piggyback on it for dealing with datasets loading
	maplock sync.RWMutex

	// handles is used to keep track of open "files"
	handles map[HandleID]*handle

	// extraHeader is an extra header we add on requests, we put cookies
	// we should use there
	extraHeader *http.Header

	// httpReaderConf is used to keep track of the configuration to pass to
	// httpreader
	httpReaderConf *httpreader.Conf

	// tokenLoadTime keeps track of when we last fetched the token from the
	// credentials file, used to decide if we should reread
	tokenLoadTime time.Time

	// serverInfo has information about the server we've connected to
	serverInfo *ServerInfo
}

type handle struct {
	reader io.ReadSeekCloser
	lock   sync.RWMutex
}

// Conf holds the configuration
type Conf struct {
	// CredentialsFile is where we pick up tokens
	CredentialsFile string
	// RootURL is the base of the URL where the sensitive data archive is
	// exposed
	RootURL string
	// ExtraCAFile can contain the name of a file read at start that can
	// contain certificates in PEM format that are then added to the
	// CA pool
	ExtraCAFile string
	// RemoveSuffix manages whatever we expose names with the
	// .c4gh suffix or not
	RemoveSuffix bool

	// DatasetsToShow limits what datasets are exposed if set
	DatasetsToShow []string

	// SpecifyUID is a flag whatever the UID should be used instead of the
	// current user id
	SpecifyUID bool
	// SpecifyGID is a flag whatever the GID should be used instead of the
	// current primary group id
	SpecifyGID bool

	// UID is the user id to use if SpecifyUID is true
	UID uint32
	// GID is the group id to use if SpecifyGID is true
	GID uint32

	// SpecifyDirPerms is a flag whatever the DirPerms should be used instead
	// of default directory permissions
	SpecifyDirPerms bool
	// SpecifyFilePerms is a flag whatever the FilePerms should be used instead
	// of default file permissions
	SpecifyFilePerms bool

	// DirPerms are the permissions to use when overriding default directory
	// permissions by setting SpecifyDirPerms
	DirPerms os.FileMode
	// FilePerms are the permissions to use when overriding default file
	// permissions by setting SpecifyFilePerms
	FilePerms os.FileMode

	// SkipLevels gives the number of levels in the directory structure
	// to skip
	SkipLevels int

	// MaxRetries is used to configure the maximum number of retries of
	// failed transfers with backoff
	MaxRetries int

	// HTTPClient allows for passing a preconfigured http.Client
	// DOING SO DISABLES DEFAULTS, INCLUDING HANDLING OF ExtraCAFile
	HTTPClient *http.Client

	// ChunkSize is carried over to httpreader and decides how much data (in
	// bytes) sdafs will ask to have read in a single operation
	ChunkSize uint64

	// CacheSize is carried over to httpreader and decides how much memory (in
	// bytes) may be used for caching
	CacheSize uint64

	// CacheMaxTTL sets the maximum TTL for cache entries, 0 means no
	// TTL-based expiry
	CacheMaxTTL time.Duration

	// HTTP1 sets whatever http1 connections should be allowed
	HTTP1 bool
	// HTTP2 sets whatever http2 connections should be allowed
	HTTP2 bool

	// MaxIdleConns is the value passed to the transport to configure maximum
	// number of idle connections (and by extension the connection pool size)
	MaxIdleConns uint
}

// inode is the struct to manage a directory entry
type inode struct {
	attr InodeAttributes

	// dir determines whatever the inode represents a "directory" (which does
	// not correspond to anything in the sensitive data archive)
	dir bool

	// loaded is used to represent whatever the corresponding dataset has
	// been loaded for an inode representing a dataset
	loaded bool

	// key is the key in the archive for the object represented by the inode
	key string

	// dataset is
	// * the dataset the inode represent for inodes representing inodes
	// * the dataset the key is valid within for inodes representing objects
	dataset string

	// entries contains the children for an inode representing a directory
	entries []Dirent

	// id is the id of this inode
	id InodeID

	// fileSize is the decrypted file size of the object for inodes representing
	// objects
	fileSize uint64

	// rawFileSize is the file size as reported by the archive, quality of this
	// has varied
	rawFileSize uint64

	// downloadURL is the expected URL suffix used to fetch file contents
	downloadURL string

	header []byte
}

// traceLevel is an extra level for more information than debug should give
const traceLevel = -12

// addInode adds the passed inode with a new id
func (s *SDAfs) addInode(n *inode) InodeID {

	s.maplock.Lock()
	i := s.nextInode
	n.id = i
	s.inodes[i] = n
	s.nextInode++
	s.maplock.Unlock()

	return i
}

// getInode fetches a specific inode
func (s *SDAfs) getInode(n InodeID) *inode {
	s.maplock.RLock()
	defer s.maplock.RUnlock()

	return s.inodes[n]
}

// getInodeOK fetches an inode and whatever it was found or not
func (s *SDAfs) getInodeOK(n InodeID) (*inode, bool) {
	s.maplock.RLock()
	defer s.maplock.RUnlock()

	inode, ok := s.inodes[n]
	return inode, ok
}

// initMaps makes sure we don't try to use maps that aren't there
func (s *SDAfs) initMaps() {

	if s.inodes == nil {
		s.inodes = make(map[InodeID]*inode)
	}

	if s.nextInode == 0 {
		s.nextInode = RootInodeID
	}

	if s.handles == nil {
		s.handles = make(map[HandleID]*handle)
	}

	if s.loading == nil {
		s.loading = make(map[string]chan struct{})
	}
}

// readToken extracts the token from the credentials file
func (s *SDAfs) readToken() (string, error) {
	if s.conf == nil {
		return "", fmt.Errorf("no configuration provided")
	}

	f, err := ini.Load(s.conf.CredentialsFile)

	if err != nil {
		return "", fmt.Errorf("error while opening credentials file %s: %w",
			s.conf.CredentialsFile,
			err)
	}

	for _, section := range f.Sections() {
		if section.HasKey("access_token") {
			token := section.Key("access_token").String()

			return token, nil
		}
	}

	return "", fmt.Errorf("no access token found in %s", s.conf.CredentialsFile)
}

func (s *SDAfs) doRequest(relPath, method string, extras ...string) (*http.Response, error) {

	reqURL, err := url.JoinPath(s.conf.RootURL, relPath)
	if err != nil {
		return nil, fmt.Errorf(
			"couldn't make full URL from root %s relative %s: %w",
			s.conf.RootURL, relPath, err)
	}

	for _, adder := range extras {
		reqURL = reqURL + adder
	}

	slog.Debug("Doing http request", "url", reqURL)
	req, err := http.NewRequest(method, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf(
			"couldn't make request for %s: %w",
			reqURL, err)
	}

	if s.token != "" {
		req.Header.Add("Authorization", fmt.Sprintf("Bearer %s", s.token))
	}

	// Add extra headers picked up, e.g. cookies
	if s.extraHeader != nil {
		for h := range *s.extraHeader {
			for _, v := range s.extraHeader.Values(h) {
				req.Header.Add(h, v)
			}
		}
	}

	return s.client.Do(req)
}

// extractCookies picks up cookies from the response and sets them for further
// use
func (s *SDAfs) extractCookies(r *http.Response) {

	slog.Log(context.Background(),
		traceLevel,
		"extracting cookies for reuse",
	)

	setCookies := r.Header.Values("set-cookie")

	newCookies := ""

	// No cookie instructions
	if len(setCookies) == 0 {
		return
	}

	// TODO: Handle flags, e.g. max-age
	for _, p := range setCookies {
		cookie, _, _ := strings.Cut(p, ";")
		if newCookies != "" {
			newCookies += "; "
		}
		newCookies = newCookies + cookie
	}

	// We can't update directly since a Header is a map, but we can create
	// a copy, update that and point to the new one.
	newHeader := s.extraHeader.Clone()
	newHeader.Set("cookie", newCookies)
	s.extraHeader = &newHeader
}

type datasetListResponse struct {
	Datasets      []string `json:"datasets"`
	NextPageToken *string  `json:"nextPageToken"`
}

func (s *SDAfs) getDatasets() error {

	datasets := make([]string, 0)
	var ds datasetListResponse

	for {

		reqURL := "/datasets"
		tokenArg := ""

		if ds.NextPageToken != nil && len(*ds.NextPageToken) != 0 {
			tokenArg = fmt.Sprintf("?pageToken=%s",
				url.QueryEscape(*ds.NextPageToken))
		}

		// json.Unmarshal doesn't clear non-existent fields so we do it

		ds.NextPageToken = nil
		ds.Datasets = []string{}

		r, err := s.doRequest(reqURL, "GET", tokenArg)
		if err != nil {
			return fmt.Errorf(
				"error while making dataset request: %w",
				err)
		}
		if r == nil {
			return fmt.Errorf("error while making dataset request: nil response")
		}

		defer func() {
			if r.Body != nil {
				r.Body.Close() //nolint:errcheck
			}
		}()

		if r.StatusCode != http.StatusOK {
			return fmt.Errorf(
				"dataset request didn't return 200, we got %d",
				r.StatusCode)
		}

		// Pick up cookies for further use
		s.extractCookies(r)

		text, err := io.ReadAll(r.Body)
		if err != nil {
			return fmt.Errorf(
				"error while reading dataset response: %w",
				err)
		}

		err = json.Unmarshal(text, &ds)
		if err != nil {
			return fmt.Errorf(
				"error while doing unmarshal of dataset list %s: %w",
				string(text), err)
		}

		if len(s.conf.DatasetsToShow) == 0 {
			// Include all datasets we can access
			datasets = append(datasets, ds.Datasets...)
		} else {

			// We need to filter datasets
			for _, dataset := range ds.Datasets {
				if slices.Contains(s.conf.DatasetsToShow, dataset) {
					datasets = append(datasets, dataset)
				}
			}
		}

		if ds.NextPageToken == nil || len(*ds.NextPageToken) == 0 {
			s.datasets = datasets

			return nil
		}

		err = r.Body.Close()
		r.Body = nil
		if err != nil {
			return fmt.Errorf("unexpected error closing body: %w", err)
		}
	}
}

type datasetFile struct {
	FileID                    string `json:"fileId"`
	DatasetFilePath           string `json:"filePath"`
	cleanPath                 string
	DecryptedFileSize         uint64 `json:"decryptedSize"`
	DecryptedFileChecksum     string `json:"decryptedFileChecksum"`
	DecryptedFileChecksumType string `json:"decryptedFileChecksumType"`
	FileSize                  uint64 `json:"size"`
	Timestamp                 time.Time
	strippedName              string
	DownloadURL               string `json:"downloadURL"`
}

func (s *SDAfs) ServerInfo() (*ServerInfo, error) {

	if s.serverInfo == nil {
		return nil, fmt.Errorf("serverinfo not available")
	}

	return s.serverInfo, nil
}

func NewSDAfs(conf *Conf) (*SDAfs, error) {
	n := new(SDAfs)
	n.conf = conf

	err := n.setup()
	if err != nil {
		return nil, fmt.Errorf("setup failed: %w", err)
	}

	si, err := n.verifyServer()
	if err != nil {
		return nil, fmt.Errorf("verification of server failed: %w (is this a download server?)", err)
	}

	n.serverInfo = si

	err = n.VerifyCredentials()

	if err != nil {
		return nil, fmt.Errorf("error while verifying credentials: %w", err)
	}

	go n.checkConnectionLoop()
	return n, nil
}

func (s *SDAfs) checkConnectionLoop() {
	for {
		time.Sleep(connectionCheckDelay)

		stat, err := os.Stat(s.conf.CredentialsFile)
		if err != nil {
			slog.Error("Failed to stat credentials file",
				"file", s.conf.CredentialsFile,
				"error", err)

			continue // Assume we don't need to do anything if we can't stat the file
		}

		// Credentials file hasn't been updated, even if the token no longer
		// works, there's nothing we can do, so continue waiting.
		if !stat.ModTime().After(s.tokenLoadTime) {
			continue
		}

		slog.Error("Credentials file changed, rereading",
			"file", s.conf.CredentialsFile)

		safeToken := s.token

		token, err := s.readToken()
		if err != nil {
			// Failed, pass for now

			slog.Error("Failed to read token from credentials file",
				"file", s.conf.CredentialsFile,
				"error", err)
			continue
		}

		s.token = token
		s.httpReaderConf.Token = token

		err = s.getDatasets()
		if err != nil {
			// The updated token was no better it seems, go back
			s.token = safeToken
			s.httpReaderConf.Token = safeToken

			slog.Error("Getting datasets failed after token reread, "+
				"reverting to previous token",
				"error", err)
			continue
		}

		s.tokenLoadTime = stat.ModTime()

	}
}

type fileListResponse struct {
	Files         []datasetFile `json:"files"`
	NextPageToken *string       `json:"nextPageToken"`
}

type datasetInfoResponse struct {
	Files     int32  `json:"files"`
	Date      string `json:"date"`
	DatasetID string `json:"datasetId"`
	Size      int64  `json:"size"`
}

func (s *SDAfs) getDatasetTimestamp(datasetName string) (time.Time, error) {
	reqURL := fmt.Sprintf("/datasets/%s", datasetName)

	t := time.Time{}
	datasetInfo := datasetInfoResponse{}

	r, err := s.doRequest(reqURL, "GET")
	if err != nil {
		return t, fmt.Errorf(
			"error while making dataset info request: %w",
			err)
	}
	defer r.Body.Close() //nolint:errcheck

	if r.StatusCode != http.StatusOK {
		return t, fmt.Errorf(
			"dataset info request didn't return 200, we got %d",
			r.StatusCode)
	}

	text, err := io.ReadAll(r.Body)
	if err != nil {
		return t, fmt.Errorf(
			"error while reading dataset info response: %w",
			err)
	}

	err = json.Unmarshal(text, &datasetInfo)
	if err != nil {
		return t, fmt.Errorf(
			"error while doing unmarshal of dataset info %v: %w",
			text, err)
	}

	t, err = time.Parse(time.RFC3339, datasetInfo.Date)
	if err != nil {
		return t, fmt.Errorf(
			"error parsing dataset timestamp: %w",
			err)
	}

	return t, nil
}

func (s *SDAfs) getDatasetContents(datasetName string) ([]datasetFile, error) {

	contents := make([]datasetFile, 0)
	fs := fileListResponse{}

	timestamp, err := s.getDatasetTimestamp(datasetName)
	if err != nil {
		return nil, fmt.Errorf(
			"dataset timestamp request failed: %w",
			err)
	}

	for {
		reqURL := fmt.Sprintf("/datasets/%s/files", datasetName)

		tokenArg := ""
		if fs.NextPageToken != nil && len(*fs.NextPageToken) != 0 {
			tokenArg = fmt.Sprintf("?pageToken=%s",
				url.QueryEscape(*fs.NextPageToken))
		}

		// json.Unmarshal won't clear fields that don't appear so do it
		fs.NextPageToken = nil
		fs.Files = []datasetFile{}

		r, err := s.doRequest(reqURL, "GET", tokenArg)
		if err != nil {
			return nil, fmt.Errorf(
				"error while making dataset request: %w",
				err)
		}

		if r == nil || r.Body == nil {
			return nil, fmt.Errorf("error while making dataset request: empty response")
		}

		defer func() {
			if r.Body != nil {
				r.Body.Close() //nolint:errcheck
			}
		}()

		if r.StatusCode != http.StatusOK {
			return nil, fmt.Errorf(
				"dataset request didn't return 200, we got %d",
				r.StatusCode)
		}

		text, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, fmt.Errorf(
				"error while reading dataset content response: %w",
				err)
		}

		err = json.Unmarshal(text, &fs)
		if err != nil {
			return nil, fmt.Errorf(
				"error while doing unmarshal of dataset contents %v: %w",
				text, err)
		}

		for i := range fs.Files {
			fs.Files[i].Timestamp = timestamp
		}

		contents = append(contents, fs.Files...)

		if fs.NextPageToken == nil || len(*fs.NextPageToken) == 0 {
			return contents, nil
		}

		err = r.Body.Close()
		r.Body = nil
		if err != nil {
			return nil, fmt.Errorf("unexpected error closing body: %w", err)
		}
	}
}

func (s *SDAfs) createRoot() error {

	if len(s.inodes) > 0 {
		// Already done
		return nil
	}

	entries := make([]Dirent, 0)

	dirAttrs := InodeAttributes{
		Nlink: 1,
		Mode:  s.DirPerms | os.ModeDir,
		Uid:   s.Owner,
		Gid:   s.Group,
		Mtime: s.startTime,
		Ctime: s.startTime,
		Atime: s.startTime,
	}

	root := inode{dir: true,
		attr: dirAttrs,
	}
	s.addInode(&root)

	for i, dataset := range s.datasets {

		datasetAttrs := dirAttrs

		ts, err := s.getDatasetTimestamp(dataset)
		if err != nil {
			return fmt.Errorf("timestamp for %s failed: %w", dataset, err)
		}

		datasetAttrs.Atime = ts
		datasetAttrs.Ctime = ts
		datasetAttrs.Mtime = ts

		datasetInode := inode{
			attr:    datasetAttrs,
			dir:     true,
			dataset: dataset,
			key:     "/",
		}

		in := s.addInode(&datasetInode)

		e := Dirent{
			Offset: DirOffset(i + 1), // #nosec G115
			Inode:  in,
			Name:   dataset,
		}

		entries = append(entries, e)
	}

	root.entries = entries
	return nil
}

// loadDataset brings in the requested dataset
func (s *SDAfs) loadDataset(dataSetName string) error {

	contents, err := s.getDatasetContents(dataSetName)
	if err != nil {
		return fmt.Errorf("error while getting contents for %s: %w",
			dataSetName, err)
	}

	var datasetBase *inode

	// Find the inode to attach stuff to by looking at the root and checking
	// entries
	for _, in := range s.getInode(RootInodeID).entries {
		if in.Name == dataSetName {
			datasetBase = s.getInode(in.Inode)

			break
		}
	}

	if datasetBase == nil {
		return fmt.Errorf("didn't find dataset %s in root inode", dataSetName)
	}

	// Go through the list of files and attach, create directory entries and
	// attach as needed
	doneDirs := make(map[string]*inode)
	doneDirs[""] = s.getInode(datasetBase.id)

	s.trimNames(contents)

	for _, entry := range contents {
		s.attachSDAObject(doneDirs, entry, dataSetName)
	}

	return nil
}

// trimNames cleans up paths and possibly removes .c4gh suffixes
func (s *SDAfs) trimNames(contents []datasetFile) {

	// We explicitly do not handle the case of cleaning of DatasetFilePath
	// leading to collisions, there's no good way to deal with such datasets
	for i := range contents {
		// Remove any starting slashes
		fp := strings.TrimLeft(contents[i].DatasetFilePath, "/")
		contents[i].cleanPath = path.Clean(fp)
	}

	for i, entry := range contents {

		_, fileName := path.Split(entry.cleanPath)

		if s.conf.RemoveSuffix {
			//	We should remove c4gh suffix
			stripped := strings.TrimSuffix(fileName, ".c4gh")
			strippedFull := strings.TrimSuffix(entry.cleanPath, ".c4gh")

			// Make sure there doesn't already exist the same name as we'd get
			// by stripping

			found := false
			for _, p := range contents {
				if p.cleanPath == strippedFull {
					found = true
					break
				}
			}

			// No problem, present the stripped name
			if !found {
				fileName = stripped
			}
		}

		(contents)[i].strippedName = fileName
	}
}

func (s *SDAfs) attachSDAObject(dirs map[string]*inode,
	entry datasetFile,
	dataSetName string) {

	split := strings.Split(entry.cleanPath, "/")

	if s.conf.SkipLevels > 0 {
		// We need at least one component (the file itself) left after
		// skipping, there's nowhere to place it otherwise
		if len(split) <= s.conf.SkipLevels {
			slog.Warn("Path too shallow for configured levels to skip, "+
				"not presenting file",
				"dataset", dataSetName,
				"path", entry.cleanPath,
				"skiplevels", s.conf.SkipLevels)

			return
		}

		split = split[s.conf.SkipLevels:]
	}

	parent := ""

	// First make sure the directory structure needed for the file exists
	for i := 1; i < len(split); i++ {
		consider := filepath.Join(split[:i]...)

		_, found := dirs[consider]

		if found {
			// Already "created" the directory for this entry
			parent = consider
			continue
		}

		// Not found, we need to make a directory entry and attach it
		// to parent

		dirInode := inode{
			attr: InodeAttributes{
				Nlink: 1,
				Mode:  s.DirPerms | os.ModeDir,
				Uid:   s.Owner,
				Gid:   s.Group,
				Mtime: s.startTime,
				Ctime: s.startTime,
				Atime: s.startTime,
			},
			dir:     true,
			dataset: dataSetName,
			key:     consider,
			entries: make([]Dirent, 0),
		}

		dIn := s.addInode(&dirInode)
		dirs[consider] = &dirInode

		parentInode := s.getInode(dirs[parent].id)

		newEntry := Dirent{
			Offset: DirOffset(len(parentInode.entries) + 1), // #nosec G115
			Inode:  dIn,
			Name:   split[i-1],
		}

		parentInode.entries = append(parentInode.entries, newEntry)

		parent = consider
	}

	// The directory structure should exist now

	dirName := filepath.Join(split[:len(split)-1]...)

	fInode := inode{
		attr: InodeAttributes{
			Nlink: 1,
			Uid:   s.Owner,
			Gid:   s.Group,
			Mtime: entry.Timestamp,
			Ctime: entry.Timestamp,
			Atime: entry.Timestamp,
			Mode:  s.FilePerms,
			Size:  entry.DecryptedFileSize,
		},
		dir:         false,
		dataset:     dataSetName,
		key:         entry.cleanPath,
		downloadURL: entry.DownloadURL,
		fileSize:    entry.DecryptedFileSize,
		rawFileSize: entry.FileSize,
	}
	fIn := s.addInode(&fInode)

	parentInode := s.getInode(dirs[dirName].id)

	newEntry := Dirent{
		Offset: DirOffset(len(parentInode.entries) + 1), // #nosec G115
		Inode:  fIn,
		Name:   entry.strippedName,
	}

	parentInode.entries = append(parentInode.entries, newEntry)

}

func idToNum(s string) uint32 {
	s = strings.TrimSpace(s)
	n, err := strconv.Atoi(s)

	if err != nil {
		slog.Error("Error while converting to number",
			"text", s,
			"error", err)
		return 0
	}

	return uint32(n) // #nosec G115
}

// setup makes various initialisations
func (s *SDAfs) setup() error {
	if s.conf == nil {
		return fmt.Errorf("no configuration specified")
	}

	currentUser, err := user.Current()
	if err == nil && runtime.GOOS != "windows" {
		currentUserID := idToNum(currentUser.Uid)
		s.Owner = currentUserID
		s.Group = idToNum(currentUser.Gid)
	} else {
		s.Owner = fallbackUid
		s.Group = fallbackGid
	}

	if s.conf.SpecifyUID {
		s.Owner = s.conf.UID
	}

	if s.conf.SpecifyGID {
		s.Group = s.conf.GID
	}

	// Always bring in system CAs
	certPool, err := x509.SystemCertPool()
	if err != nil {
		return fmt.Errorf("error while picking up system CA pool: %w", err)
	}

	tlsConfig := &tls.Config{RootCAs: certPool}

	// Check if any extra and add if requested
	if len(s.conf.ExtraCAFile) > 0 {
		caFile, err := os.Open(s.conf.ExtraCAFile)

		if err != nil {
			return fmt.Errorf("error while opening extra CA file %s: %w",
				s.conf.ExtraCAFile,
				err)
		}

		defer caFile.Close() //nolint:errcheck

		pems, err := io.ReadAll(caFile)
		if err != nil {
			return fmt.Errorf("error while reading extra CA file %s: %w",
				s.conf.ExtraCAFile,
				err)
		}

		ok := certPool.AppendCertsFromPEM(pems)
		if !ok {
			return fmt.Errorf("no certificates acquired from %s, bailing out",
				s.conf.ExtraCAFile)
		}
	}

	//
	if s.conf.HTTPClient != nil {
		s.client = s.conf.HTTPClient
	} else {
		transport := http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			MaxIdleConns:          int(s.conf.MaxIdleConns),
			TLSClientConfig:       tlsConfig,
			TLSHandshakeTimeout:   30 * time.Second,
			ExpectContinueTimeout: 10 * time.Second,
			IdleConnTimeout:       1800 * time.Second,
			ForceAttemptHTTP2:     s.conf.HTTP2,
			Protocols:             new(http.Protocols),
		}

		transport.Protocols.SetHTTP1(s.conf.HTTP1)
		transport.Protocols.SetHTTP2(s.conf.HTTP2)
		transport.Protocols.SetUnencryptedHTTP2(false)

		jar, err := cookiejar.New(
			&cookiejar.Options{
				PublicSuffixList: publicsuffix.List,
			})

		if err != nil {
			return fmt.Errorf("unexpected error setting up cookiejar: %w",
				err)
		}

		s.client = &http.Client{
			Transport: &transport,
			Jar:       jar,
		}
	}

	s.DirPerms = 0500
	s.FilePerms = 0400

	if s.conf.SpecifyDirPerms {
		s.DirPerms = s.conf.DirPerms
	}

	if s.conf.SpecifyFilePerms {
		s.FilePerms = s.conf.FilePerms
	}

	s.initMaps()

	s.startTime = time.Now()

	publicKey, privateKey, err := keys.GenerateKeyPair()

	if err != nil {
		return fmt.Errorf("unexpected error while generating c4gh keypair: %w",
			err)
	}
	s.privateC4GHkey = privateKey
	w := new(bytes.Buffer)

	err = keys.WriteCrypt4GHX25519PublicKey(w, publicKey)

	if err != nil {
		return fmt.Errorf("error when writing public key: %w", err)
	}

	publicKeyEncoded := base64.StdEncoding.EncodeToString(w.Bytes())
	s.publicC4GHkey = publicKeyEncoded

	header := make(http.Header)
	s.extraHeader = &header
	s.extraHeader.Add("X-C4GH-Public-Key", publicKeyEncoded)
	s.extraHeader.Add("SDA-Client-Version", sdaCliVersion)

	s.httpReaderConf = &httpreader.Conf{
		Token:       s.token,
		Client:      s.client,
		Headers:     s.extraHeader,
		MaxRetries:  s.conf.MaxRetries,
		ChunkSize:   s.conf.ChunkSize,
		CacheSize:   s.conf.CacheSize,
		CacheMaxTTL: s.conf.CacheMaxTTL,
	}

	return nil
}

func (s *SDAfs) VerifyCredentials() error {

	token, err := s.readToken()
	if err != nil {
		return fmt.Errorf("error while getting token: %w",
			err)
	}

	s.token = token
	s.httpReaderConf.Token = token
	s.tokenLoadTime = time.Now()

	err = s.getDatasets()
	if err != nil {
		return fmt.Errorf("error while getting datasets: %w",
			err)
	}

	err = s.createRoot()
	if err != nil {
		return fmt.Errorf("error while creating root: %w",
			err)
	}

	return nil
}

// checkPerms verifies that the operation
func (s *SDAfs) checkPerms(o *OpContext) error {
	if s.Owner == o.Uid {
		return nil
	}

	// TODO: Simplified check here is enough?
	if s.FilePerms&4 == 0 {
		return EACCES
	}

	return nil

	// return EINVAL?
}

// GetInodeAttributes fills in the required attributes for the given inode
func (s *SDAfs) GetInodeAttributes(
	_ context.Context,
	op *GetInodeAttributesOp) error {

	in, ok := s.getInodeOK(op.Inode)
	if !ok {
		return ENOENT
	}

	op.Attributes = in.attr

	return nil
}

// checkLoaded checks if the dataset the inode is the base for is already
// loaded and loads it if not. If someone else is already loading the dataset,
// it waits for that to finish.
func (s *SDAfs) checkLoaded(ctx context.Context, i *inode) error {
	s.maplock.Lock()

	for {
		if i.loaded {
			s.maplock.Unlock()
			return nil
		}

		wait, exists := s.loading[i.dataset]
		if !exists {
			break
		}

		// Someone else is loading this dataset, wait for them to finish and
		// check again (if they failed, we'll give it a go ourselves)
		s.maplock.Unlock()

		select {
		case <-wait:
		case <-ctx.Done():
			return fmt.Errorf("interrupted while waiting for %s to load: %w",
				i.dataset, syscall.EINTR)
		}

		s.maplock.Lock()
	}

	// maplock is held here (and we shouldn't get here if we shouldn't load)
	done := make(chan struct{})
	s.loading[i.dataset] = done
	s.maplock.Unlock()

	slog.Info("Loading dataset", "dataset", i.dataset)

	err := s.loadDatasetSignalling(i, done)

	if err != nil {
		slog.Error("Couldn't load dataset",
			"dataset", i.dataset,
			"error", err)
		return fmt.Errorf("couldn't load dataset %s: %w", i.dataset, err)
	}

	return nil
}

// loadDatasetSignalling loads the dataset for i and then, even if loading
// panics, removes the entry in loading and closes done so that waiters
// are released instead of hanging forever
func (s *SDAfs) loadDatasetSignalling(i *inode, done chan struct{}) (err error) {

	loaded := false

	defer func() {
		s.maplock.Lock()
		delete(s.loading, i.dataset)
		i.loaded = loaded
		s.maplock.Unlock()
		close(done)
	}()

	err = s.loadDataset(i.dataset)

	if err != nil {
		return fmt.Errorf("error while loading dataset: %w", err)
	}

	loaded = true
	return nil
}

func (s *SDAfs) LookUpInode(
	ctx context.Context,
	op *LookUpInodeOp) error {

	parent, ok := s.getInodeOK(op.Parent)
	if !ok {
		return ENOENT
	}

	if parent.key == "/" {
		err := s.checkLoaded(ctx, parent)

		if err != nil {
			slog.Info("Returning error from LookUpInode",
				"requestedname", op.Name, "error", err)
			return fmt.Errorf("LookUpInode checkLoaded error: %w", err)
		}
	}

	var child *inode
	found := false

	for _, entry := range parent.entries {
		if entry.Name == op.Name {
			found = true
			child = s.getInode(entry.Inode)
			break
		}
	}

	// Not found in list
	if !found {
		return ENOENT
	}

	// Copy over information.
	op.Entry.Child = child.id
	op.Entry.Attributes = child.attr

	return nil
}

func (s *SDAfs) StatFS(
	_ context.Context,
	op *StatFSOp) error {
	// TODO: Should we fill this in better?

	op.BlockSize = 65536

	return nil
}

// OpenFile provides open(2)
func (s *SDAfs) OpenFile(
	_ context.Context,
	op *OpenFileOp) error {

	err := s.checkPerms(&op.OpContext)
	if err != nil {
		slog.Log(context.Background(),
			traceLevel,
			"Returning permission error for open",
			"inode", op.Inode,
			"err", err)

		return err
	}

	in, found := s.getInodeOK(op.Inode)
	if !found {
		slog.Info("OpenFile of non-existent file", "inode", op.Inode)

		return ENOENT
	}

	if in.dir {
		slog.Info("OpenFile of directory", "inode", op.Inode)

		return EINVAL
	}

	if len(in.downloadURL) == 0 {
		slog.Info("Missing downloadURL in inode", "inode", op.Inode)

		return EINVAL
	}

	contentsURL, err := url.JoinPath(s.conf.RootURL, in.downloadURL, "content")
	if err != nil {
		slog.Error("OpenFile failed - JoinPath error",
			"error", err)

		return EIO
	}

	contentsReader, err := httpreader.NewHTTPReader(s.httpReaderConf,
		&httpreader.Request{FileURL: contentsURL,
			ObjectSize: in.rawFileSize})
	if err != nil {
		slog.Error("OpenFile failed - error while creating reader",
			"key", in.key,
			"error", err)
		return EIO
	}

	// Headers are small enough that we cache them in the inodes for now,
	// we canrevisit for some kind of expiring cache if needed
	s.maplock.RLock()
	header := in.header
	s.maplock.RUnlock()

	if header == nil {
		header, err = s.getHeaderBytes(in)

		if err != nil {
			slog.Error("OpenFile failed - error while fetching header",
				"key", in.key,
				"error", err)
			return EIO
		}

		s.maplock.Lock()
		in.header = header
		s.maplock.Unlock()
	}
	headerReader := bytes.NewReader(in.header)

	var inodeReader io.ReadSeekCloser

	combinedReader, err := httpreader.SeekableMultiReader(headerReader, contentsReader)

	if err != nil {
		slog.Error("OpenFile failed - SeekableMultiReader error",

			"key", in.key,
			"error", err)

		return EIO
	}

	inodeReader, err = streaming.NewCrypt4GHReader(combinedReader, s.privateC4GHkey, nil)

	if err != nil {

		slog.Error("Crypt4GHReader creation failed",
			"key", in.key,
			"error", err)
		return EIO
	}

	// Note: HTTPReader supports Close but doesn't really care for it so
	// we don't go through the trouble of closing it at the end if we're doing
	// crypt4gh

	s.maplock.Lock()
	defer s.maplock.Unlock()

	id, err := s.getNewIDLocked()

	if err != nil {
		slog.Debug("OpenFile id acquisition failed",
			"error", err)
		return fmt.Errorf("error while getting new ID: %w", err)
	}

	s.handles[id] = &handle{reader: inodeReader}
	op.Handle = id

	return nil
}

// getHeaderBytes returns a byte slice for the header object
func (s *SDAfs) getHeaderBytes(i *inode) ([]byte, error) {

	headerURL, err := url.JoinPath(i.downloadURL, "header")
	if err != nil {
		return nil, fmt.Errorf(
			"error from joinpath for header request: %w",
			err)
	}

	r, err := s.doRequest(headerURL, "GET")
	if err != nil {
		return nil, fmt.Errorf(
			"error while making header request: %w",
			err)
	}

	defer r.Body.Close() //nolint:errcheck

	if r.StatusCode != http.StatusOK {
		return nil, fmt.Errorf(
			"header request didn't return 200, we got %v",
			r.StatusCode)
	}

	headerContents, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, fmt.Errorf(
			"error while reading header response: %w",
			err)
	}

	return headerContents, nil
}

// ReleaseFileHandle provides close(2)
func (s *SDAfs) ReleaseFileHandle(
	_ context.Context,
	op *ReleaseFileHandleOp) error {

	s.maplock.Lock()

	r, exist := s.handles[op.Handle]
	if !exist {
		s.maplock.Unlock()
		// Bad file handle
		return EINVAL
	}

	delete(s.handles, op.Handle)
	s.maplock.Unlock()

	r.lock.Lock()
	defer r.lock.Unlock()

	err := r.reader.Close()

	if err != nil {
		slog.Warn("Ignoring failure for closing file handle", "err", err)
	}
	return nil
}

// getRandomID returns a random uint64
func getRandomID() (uint64, error) {
	b := make([]byte, 8)
	got, err := rand.Read(b)

	if err != nil {
		return 0, fmt.Errorf("error while reading random number: %w", err)
	}

	if got != 8 {
		return 0, fmt.Errorf("got less data when expected - %d instead of 8",
			got)
	}

	var v uint64
	for _, c := range b {
		v = v*256 + uint64(c)
	}

	return v, nil
}

// getNewIdLocked generates an id that isn't previously used
func (s *SDAfs) getNewIDLocked() (HandleID, error) {
	for {
		newID, err := getRandomID()
		if err != nil {
			return 0, fmt.Errorf("couldn't make random id: %w", err)
		}

		id := HandleID(newID)
		_, exist := s.handles[id]
		if !exist {
			return id, nil
		}
	}
}

func (s *SDAfs) ReadFile(
	_ context.Context,
	op *ReadFileOp) error {

	s.maplock.RLock()
	r, exist := s.handles[op.Handle]

	if !exist {
		s.maplock.RUnlock()

		slog.Info("ReadFile called for handle that doesn't exist",
			"handle", op.Handle)
		return EIO
	}

	s.maplock.RUnlock()

	// Don't hold maplock while waiting for the handle lock, another read on
	// the same handle may take a while and would then block everyone needing
	// maplock for writing (and, since RWMutex favours writers, all readers
	// after them)
	r.lock.Lock()
	defer r.lock.Unlock()

	pos, err := r.reader.Seek(op.Offset, io.SeekStart)
	if err != nil || pos != op.Offset {
		slog.Info("Seek failed or didn't return expected result",
			"handle", op.Handle,
			"error", err)
		return EIO
	}

	// A short read is taken as end of file, so make sure to fill the buffer
	// if we can
	op.BytesRead, err = io.ReadFull(r.reader, op.Dst)

	// Special case: FUSE doesn't expect us to return io.EOF.
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return nil
	}

	if err != nil {
		slog.Info("Reading gave error",
			"handle", op.Handle,
			"error", err)
		return fmt.Errorf("read failed: %w", EIO)
	}

	return nil
}
func (s *SDAfs) OpenDir(
	_ context.Context,
	op *OpenDirOp) error {

	// Just check if access is allowed
	return s.checkPerms(&op.OpContext)
}

func (s *SDAfs) ReadDir(
	ctx context.Context,
	op *ReadDirOp) error {

	info, ok := s.getInodeOK(op.Inode)
	if !ok {
		slog.Info("ReadDir called for non-existent directory",
			"inode", op.Inode)
		return ENOENT
	}

	if !info.dir {
		slog.Info("ReadDir called for something that is not a directory",
			"inode", op.Inode)
		return EIO
	}

	if info.key == "/" {
		err := s.checkLoaded(ctx, info)
		if err != nil {
			return fmt.Errorf("ReadDir got an error from checkLoaded: %w", err)
		}
	}

	s.maplock.RLock()
	defer s.maplock.RUnlock()

	entries := info.entries

	if op.Offset > DirOffset(len(entries)) {
		return nil
	}

	op.Entries = slices.Clone(entries[op.Offset:])

	return nil
}

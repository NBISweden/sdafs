package main

import (
	"bytes"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tj/assert"
)

// The handling of checking things that should exit is based on
// https://stackoverflow.com/a/33404435

func goodMountpoint(t *testing.T) string {
	if runtime.GOOS == "linux" {
		return t.TempDir()
	}

	// macOS/Windows - mount point may not exist
	return filepath.Join(t.TempDir(), "doesnotexist")
}

func TestConfOptionNoMountPoint(t *testing.T) {
	if os.Getenv("BE_CRASHER") == "1" {
		getConfigs()
		return
	}

	runExiting(t, "TestConfOptionNoMountPoint", false, "Usage:")
}

func TestVersion(t *testing.T) {
	if os.Getenv("BE_CRASHER") == "1" {
		os.Args = []string{"binary", "-version"}
		flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
		flag.Parse()
		getConfigs()
		return
	}

	runExiting(t, "TestVersion", true, "sdafs version")
}

func TestBadChunkSize(t *testing.T) {
	if os.Getenv("BE_CRASHER") == "1" {
		os.Args = []string{"binary", "-chunksize", "30", goodMountpoint(t)}
		flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
		flag.Parse()
		getConfigs()
		return
	}

	runExiting(t, "TestBadChunkSize", false, "Chunk size")
}

func TestBadMaxRetries(t *testing.T) {
	if os.Getenv("BE_CRASHER") == "1" {
		os.Args = []string{"binary", "-maxretries", "90", goodMountpoint(t)}
		flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
		flag.Parse()
		getConfigs()
		return
	}

	runExiting(t, "TestBadMaxRetries", false, "Max retries")
}

func TestBadUID(t *testing.T) {
	if os.Getenv("BE_CRASHER") == "1" {
		os.Args = []string{"binary", "-owner", "9000000000", goodMountpoint(t)}
		flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
		flag.Parse()
		getConfigs()
		return
	}

	runExiting(t, "TestBadUID", false, "uid requested larger")
}

func TestBadGID(t *testing.T) {
	if os.Getenv("BE_CRASHER") == "1" {
		os.Args = []string{"binary", "-group", "80000000000", goodMountpoint(t)}
		flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
		flag.Parse()
		getConfigs()
		return
	}

	runExiting(t, "TestBadGID", false, "gid requested larger")
}

func TestConfOptions(t *testing.T) {
	safeArgs := os.Args

	mp := goodMountpoint(t)
	os.Args = []string{"binary", mp}
	flag.Parse()
	c := getConfigs()

	assert.Equal(t, mp, c.mountPoint,
		"Didn't pick up expected mountpoint")

	assert.Equal(t, false, c.foreground,
		"Not default value of foreground as expected")

	assert.Equal(t, time.Duration(0), c.sdafsconf.CacheMaxTTL, "Unexpected default cachettl")

	assert.Equal(t, false, c.sdafsconf.SpecifyGID,
		"group wasn't passed but SpecifyGID is set")
	assert.Equal(t, false, c.sdafsconf.SpecifyUID,
		"owner wasn't passed but SpecifyGID is set")

	mp = goodMountpoint(t)

	os.Args = []string{"binary", "-log", "somelog", "-foreground", mp}
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	flag.Parse()
	c = getConfigs()

	assert.Equal(t, mp, c.mountPoint,
		"Didn't pick up expected mountpoint")

	assert.Equal(t, true, c.foreground,
		"Not value of foreground as expected")

	assert.Equal(t, "somelog", c.logFile,
		"Not value of logfile as expected")

	mp = goodMountpoint(t)
	os.Args = []string{"binary", mp}
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	flag.Parse()
	c = getConfigs()

	assert.Equal(t, mp, c.mountPoint,
		"Didn't pick up expected mountpoint")

	assert.Equal(t, false, c.foreground,
		"Not value of foreground as expected")

	assert.Equal(t, "sdafs.log", c.logFile,
		"Not value of logfile as expected")

	mp = goodMountpoint(t)
	os.Args = []string{"binary", "-foreground", mp}
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	flag.Parse()
	c = getConfigs()

	assert.Equal(t, mp, c.mountPoint,
		"Didn't pick up expected mountpoint")

	assert.Equal(t, true, c.foreground,
		"Not value of foreground as expected")

	assert.Equal(t, "", c.logFile,
		"Not value of logfile as expected")

	assert.Equal(t, false, c.sdafsconf.SpecifyDirPerms,
		"Not default value for dirperms as expected")

	assert.Equal(t, false, c.sdafsconf.SpecifyFilePerms,
		"Not default value for fileperms as expected")

	mp = goodMountpoint(t)
	os.Args = []string{"binary", "-open", mp}
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	flag.Parse()
	c = getConfigs()

	assert.Equal(t, mp, c.mountPoint,
		"Didn't pick up expected mountpoint")

	assert.Equal(t, true, c.sdafsconf.SpecifyDirPerms,
		"Not default value for dirperms as expected")

	assert.Equal(t, true, c.sdafsconf.SpecifyFilePerms,
		"Not default value for fileperms as expected")

	assert.Equal(t, os.FileMode(0555), c.sdafsconf.DirPerms,
		"Not default value for dirperms as expected")

	assert.Equal(t, os.FileMode(0444), c.sdafsconf.FilePerms,
		"Not default value for fileperms as expected")

	defaultCacheWithMem := c.sdafsconf.CacheSize

	mp = goodMountpoint(t)
	os.Args = []string{"binary", "-cachesize", "10", mp}
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	flag.Parse()
	c = getConfigs()

	assert.Equal(t, mp, c.mountPoint,
		"Didn't pick up expected mountpoint")

	assert.Equal(t, uint64(10*1024*1024), c.sdafsconf.CacheSize,
		"Did not see expected cache size")

	mp = goodMountpoint(t)
	os.Args = []string{"binary", "-cachemempercent", "90", mp}
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	flag.Parse()
	c = getConfigs()

	assert.Equal(t, mp, c.mountPoint,
		"Didn't pick up expected mountpoint")

	assert.Less(t, uint64(0), c.sdafsconf.CacheSize,
		"Cache size not picked up from memory as expected ")

	assert.Greater(t, c.sdafsconf.CacheSize, defaultCacheWithMem,
		"Cache with 90% of RAM not larger than with default (8%)")

	mp = goodMountpoint(t)
	os.Args = []string{"binary", "-owner", "20", mp}
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	flag.Parse()
	c = getConfigs()
	assert.Equal(t, true, c.sdafsconf.SpecifyUID,
		"owner passed but not reflected in sdafs config")
	assert.Equal(t, uint32(20), c.sdafsconf.UID,
		"unexpected uid in sdafs config")

	// test group flag
	mp = goodMountpoint(t)
	os.Args = []string{"binary", "-group", "30", mp}
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	flag.Parse()
	c = getConfigs()
	assert.Equal(t, true, c.sdafsconf.SpecifyGID,
		"group passed but not reflected in sdafs config")
	assert.Equal(t, uint32(30), c.sdafsconf.GID,
		"unexpected gid in sdafs config")

	// test datasets flag
	mp = goodMountpoint(t)
	os.Args = []string{"binary", "-datasets", "abcdefg,hijk", mp}
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	flag.Parse()
	c = getConfigs()

	assert.Equal(t, []string{"abcdefg", "hijk"}, c.sdafsconf.DatasetsToShow,
		"dataset options not parsed as expected")

	mp = goodMountpoint(t)
	os.Args = []string{"binary", mp}
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	flag.Parse()
	c = getConfigs()
	assert.Equal(t, 0, len(c.sdafsconf.DatasetsToShow),
		"Unexpected datasets limit")

	mp = goodMountpoint(t)
	os.Args = []string{"binary", "-cachettl", "4h20m30s", mp}
	flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
	flag.Parse()
	c = getConfigs()

	assert.Equal(t, 4*time.Hour+20*time.Minute+30*time.Second, c.sdafsconf.CacheMaxTTL,
		"Didn't pick up cachettl as expected")

	os.Args = safeArgs
}

func TestRepoint(t *testing.T) {

	tmpdir, err := os.MkdirTemp("", "logdir")
	assert.Nil(t, err, "Couldn't make temporary log dir")
	fileName := fmt.Sprintf("%s/sdafs.log", tmpdir)

	m := mainConfig{logFile: fileName}
	repointLog(m)
	st, err := os.Stat(fileName)

	// Allow releasing our file reference
	log.SetOutput(os.Stdout)

	assert.Nil(t, err, "Log isn't there")
	assert.False(t, st.IsDir(), "Logfile is a directory")

	err = os.RemoveAll(tmpdir)
	assert.Nil(t, err, "Cleanup failed")
}

func runExiting(t *testing.T,
	testName string,
	shouldSucceed bool,
	inOutput string) {
	cmd := exec.Command(os.Args[0], "-test.run="+testName)
	stderr := bytes.Buffer{}
	stdout := bytes.Buffer{}
	cmd.Stderr = &stderr
	cmd.Stdout = &stdout

	cmd.Env = append(os.Environ(), "BE_CRASHER=1")
	err := cmd.Run()

	e, ok := err.(*exec.ExitError)

	allOutput := stdout.String() + stderr.String()

	if !strings.Contains(allOutput, inOutput) {
		t.Fatalf("%v required in output but not found in text %v",
			inOutput,
			allOutput)
	}

	if shouldSucceed && ok == false {
		// No error but not expected
		return
	}

	if ok && e.Success() == shouldSucceed {
		return
	}

	if !shouldSucceed && !ok {
		t.Fatalf("no error when we expect one from %v", testName)
	}

	t.Fatalf("Bad exit status from process - expected success was %v but "+
		"actual %v for %v (err: %v)",
		shouldSucceed,
		e.Success(),
		testName,
		err)
}

func TestRepointLogFail(t *testing.T) {

	// https://stackoverflow.com/a/33404435
	if os.Getenv("BE_CRASHER") == "1" {
		m := mainConfig{logFile: "/doesntexist/somefile"}
		repointLog(m)
		return
	}
	runExiting(t, "TestRepointLogFail", false, "Couldn't open requested log file")
}

func TestBadMount(t *testing.T) {

	// https://stackoverflow.com/a/33404435
	if os.Getenv("BE_CRASHER") == "1" {
		os.Args = []string{"binary", "/does/not/exist"}
		flag.CommandLine = flag.NewFlagSet("test", flag.ContinueOnError)
		flag.Parse()
		main()
		return
	}
	runExiting(t, "TestBadMount", false, "desired mount point")
}

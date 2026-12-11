// Package utils contains common shared functions between dependencies to update
package utils

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

func RunCommandListWithWorkDir(workingDir string, commands [][]string) error {
	for _, command := range commands {

		_, _, err := RunCommandWithWorkDir(workingDir, command...)
		if err != nil {
			return err
		}
	}
	return nil
}

func RunCommandWithWorkDir(workingDir string, cmdList ...string) (string, string, error) {
	fmt.Printf("%v:\n", cmdList)

	cmd := exec.Command(cmdList[0], cmdList[1:]...) // #nosec G204 -- Command is used with a trusted source
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Dir = workingDir
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	stdoutStr := stdout.String()
	stderrStr := stderr.String()

	fmt.Println(stdoutStr, stderrStr)

	fmt.Println()

	return stdoutStr, stderrStr, err
}

func ExitWithError(err error) {
	fmt.Println("ERROR:", err)
	os.Exit(1)
}

func StripImagePrefix(line string) string {
	line = strings.TrimSpace(line)

	if !strings.HasPrefix(line, "image:") {
		ExitWithError(fmt.Errorf("unexpected image format on line: %s", line))
		return ""
	}

	return strings.TrimPrefix(line, "image: ")
}

func GrepForString(contents string, str string) []string {
	var res []string

	for _, line := range strings.Split(contents, "\n") {
		if strings.Contains(line, str) {
			res = append(res, line)
		}
	}

	return res
}

func RemoveDuplicateLines(in []string) []string {
	mapRes := map[string]any{}

	for _, inVal := range in {
		mapRes[inVal] = inVal
	}

	var res []string

	for k := range mapRes {
		res = append(res, k)
	}

	return res
}

func CopyFile(srcParam, dstParam string) (err error) {
	srcFile, err := os.Open(srcParam) // #nosec G304 -- File is opened with a trusted source
	if err != nil {
		return fmt.Errorf("could not open source file %s: %w", srcParam, err)
	}
	defer srcFile.Close()

	destFile, err := os.Create(dstParam) // #nosec G304 -- File is created with a trusted source
	if err != nil {
		return fmt.Errorf("could not create destination file %s: %w", dstParam, err)
	}
	defer func() {
		if closeErr := destFile.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("could not close destination file %s: %w", dstParam, closeErr)
		}
	}()

	_, err = io.Copy(destFile, srcFile)
	if err != nil {
		return fmt.Errorf("could not copy content from %s to %s: %w", srcParam, dstParam, err)
	}

	return nil
}

func FileExists(filename string) (bool, error) {
	info, err := os.Stat(filename)
	if err == nil {
		if info.IsDir() {
			return false, nil
		}
		return true, nil
	}

	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	return false, err
}

func GetFileContentsAsLines(filePath string) []string {
	bytes, err := os.ReadFile(filePath) // #nosec G304 -- File is read with a trusted source
	if err != nil {
		ExitWithError(fmt.Errorf("unable to get "+filePath+": %v", err))
		return nil
	}

	return strings.Split(string(bytes), "\n")
}

// CloneRepoIntoTempDir clones a specific repo into a temp directory
func CloneRepoIntoTempDir(repoURL, latestReleaseVersionTag string) (string, error) {
	url, err := url.Parse(repoURL)
	if err != nil {
		return "", err
	}
	cleanPath := strings.TrimRight(url.Path, "/")
	outputDir := path.Base(cleanPath)

	tmpDir, err := os.MkdirTemp("", "temp-repo")
	if err != nil {
		return "", err
	}

	if _, _, err := RunCommandWithWorkDir(tmpDir, "git", "clone",
		"--depth", "1",
		"--branch", latestReleaseVersionTag,
		"--single-branch",
		"--no-tags",
		"-c", "advice.detachedHead=false",
		repoURL,
		outputDir); err != nil {
		return "", err
	}

	newWorkDir := filepath.Join(tmpDir, outputDir)

	return newWorkDir, nil
}

// RetrieveSHA256DigestUsingSkopeo determines the SHA256 digest value for a given container image
func RetrieveSHA256DigestUsingSkopeo(url string) (*ProcessedContainerImage, error) {
	stdout, _, err := RunCommandWithWorkDir("", "skopeo", "inspect", "--no-tags", "--override-os", "linux", "--override-arch", "amd64", "docker://"+url)
	if err != nil {
		return nil, fmt.Errorf("unexpected skopeo error: %w", err)
	}

	// Skopeo inspect output looks like this:
	// 	{
	//     "Name": "quay.io/argoproj/argocd",
	//     "Digest": "sha256:a36ab0c0860c77159c16e04c7e786e7a282f04889ba9318052f0b8897d6d2040",
	//     "RepoTags": [],
	//     "Created": "2025-08-25T15:56:23.164856076Z",
	// 	# (...)
	//     "Architecture": "amd64",
	//     "Os": "linux",
	// }

	// Extract Digest value from JSON
	var jsonMap map[string]any
	if err := json.Unmarshal([]byte(stdout), &jsonMap); err != nil {
		return nil, fmt.Errorf("unexpected unmarshal error: %w", err)
	}

	digestVal, ok := jsonMap["Digest"]
	if !ok || digestVal == nil {
		return nil, fmt.Errorf("unable to extract digest val for %s: key missing or nil", url)
	}

	sha256Digest, ok := digestVal.(string)
	if !ok || sha256Digest == "" {
		return nil, fmt.Errorf("unable to extract digest val for %s: not a valid string", url)
	}

	return &ProcessedContainerImage{
		Version:      url[strings.Index(url, ":")+1:],
		SHA256Digest: sha256Digest,
	}, nil
}

// processedContainerImage is the return values for processedContainerImage
type ProcessedContainerImage struct {
	Version      string // version string portion of container image URL, e.g. 'v3.1.1'
	SHA256Digest string // 'sha256:(...)' digest value of container image from skopeo. string includes 'sha256:' prefix
}

// ReadTargetVersionFromMakefile reads the target version from supplied variable in Makefile
func ReadTargetVersionFromMakefile(operatorRoot, variable string) string {
	// Target version in Makefile looks like this:
	// ARGO_CD_TARGET_VERSION ?= 3.1.1

	fileToRead := filepath.Join(operatorRoot, "Makefile")

	bytes, err := os.ReadFile(fileToRead) // #nosec G304 -- File is read with a trusted source
	if err != nil {
		ExitWithError(fmt.Errorf("unable to read %s: %v", fileToRead, err))
		return ""
	}

	matches := GrepForString(string(bytes), fmt.Sprintf("%s ?= ", variable))

	if len(matches) != 1 {
		ExitWithError(fmt.Errorf("unexpected number of matches for %s: %v", variable, matches))
		return ""
	}

	line := matches[0]

	if strings.Contains(line, "#") {
		ExitWithError(fmt.Errorf("version line should not contain any comments"))
		return ""
	}

	setIndex := strings.Index(line, "?=")

	res := strings.TrimSpace(line[setIndex+2:])

	if !strings.HasPrefix(res, "v") {
		res = "v" + res
	}

	return res
}

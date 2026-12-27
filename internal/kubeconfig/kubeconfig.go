// Copyright ectobase contributors
// SPDX-License-Identifier: Apache-2.0

// Package kubeconfig adds contexts to the kubeconfig that kubectl uses, and removes them.
//
// It changes only what is its own: every other entry keeps its content, its place and its
// comments. It takes the lock that kubectl takes, and puts the new file in the place of the
// old one in one step, with its mode.
package kubeconfig

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"go.yaml.in/yaml/v3"
)

// Context is a context with a cluster and a user of the same name.
type Context struct {
	Name      string
	Namespace string
	Server    string
	// CA is the CA of the server, and Certificate and Key are the user's, all in PEM.
	CA, Certificate, Key []byte
}

// Files are the kubeconfigs that kubectl reads without --kubeconfig: those of $KUBECONFIG, or
// ~/.kube/config.
func Files() ([]string, error) {
	var files []string
	for _, f := range filepath.SplitList(os.Getenv("KUBECONFIG")) {
		if f != "" && !slices.Contains(files, f) {
			files = append(files, f)
		}
	}
	if len(files) > 0 {
		return files, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return []string{filepath.Join(home, ".kube", "config")}, nil
}

// target is the file of files to which kubectl adds a context: the first that is there, or the
// last if none is.
func target(files []string) (string, error) {
	if len(files) == 0 {
		return "", errors.New("no kubeconfig")
	}
	for _, f := range files {
		if _, err := os.Stat(f); err == nil {
			return f, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	return files[len(files)-1], nil
}

// Add adds contexts, and makes the first of them the current one. An entry that is there under
// the same name is replaced. It returns the file that it changed.
func Add(files []string, contexts []Context) (file string, err error) {
	if file, err = target(files); err != nil {
		return "", err
	}
	names := make([]string, 0, len(contexts))
	for _, c := range contexts {
		names = append(names, c.Name)
	}
	return file, edit(file, names, func(c *config) error {
		for _, x := range contexts {
			at := map[string]any{"cluster": x.Name, "user": x.Name}
			if x.Namespace != "" {
				at["namespace"] = x.Namespace
			}
			encode := base64.StdEncoding.EncodeToString
			for _, e := range []struct {
				list, key string
				value     map[string]any
			}{
				{"clusters", "cluster", map[string]any{"certificate-authority-data": encode(x.CA), "server": x.Server}},
				{"contexts", "context", at},
				{"users", "user", map[string]any{"client-certificate-data": encode(x.Certificate), "client-key-data": encode(x.Key)}},
			} {
				if err := c.set(e.list, x.Name, e.key, e.value); err != nil {
					return err
				}
			}
		}
		c.setCurrent(contexts[0].Name)
		return nil
	})
}

// Remove removes the contexts names from each of files that has them. If one of them is the
// current context there, before gets that again, or no context if there is none of that name
// in files any more.
func Remove(files []string, names []string, before string) error {
	known := false
	for _, f := range files {
		c, err := read(f)
		if err != nil {
			return err
		}
		known = known || before != "" && !slices.Contains(names, before) && c.has("contexts", before)
	}
	if !known {
		before = ""
	}
	for _, f := range files {
		c, err := read(f)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(names, c.any) && !slices.Contains(names, c.current()) {
			continue // no write without need
		}
		if err := edit(f, names, func(c *config) error {
			for _, list := range lists {
				c.remove(list, names)
			}
			if slices.Contains(names, c.current()) {
				elsewhere, err := Current(slices.DeleteFunc(slices.Clone(files), func(x string) bool { return x == f }))
				if err != nil {
					return err
				}
				if elsewhere == before {
					c.dropCurrent()
				} else {
					c.setCurrent(before)
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// Current is the current context of files: that of the first which has one.
func Current(files []string) (string, error) {
	for _, f := range files {
		c, err := read(f)
		if err != nil {
			return "", err
		}
		if name := c.current(); name != "" {
			return name, nil
		}
	}
	return "", nil
}

var lists = []string{"clusters", "contexts", "users"}

const currentContext = "current-context"

// config is a kubeconfig as its text has it.
type config struct {
	document yaml.Node
	root     *yaml.Node // a mapping
	// indented: its lists are further to the right than their names. kubectl writes them below.
	indented bool
}

func read(file string) (*config, error) {
	raw, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	c, err := parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return c, nil
}

func parse(raw []byte) (*config, error) {
	c := &config{}
	if err := yaml.Unmarshal(raw, &c.document); err != nil {
		return nil, err
	}
	if c.document.Kind == 0 {
		if err := yaml.Unmarshal([]byte("apiVersion: v1\nkind: Config\nclusters: []\ncontexts: []\nusers: []\n"), &c.document); err != nil {
			return nil, err
		}
	}
	c.root = c.document.Content[0]
	if c.root.Kind != yaml.MappingNode {
		return nil, errors.New("it is no kubeconfig")
	}
	for _, name := range lists {
		if l := c.value(name); l != nil && l.Kind != yaml.SequenceNode && l.Tag != "!!null" {
			return nil, fmt.Errorf("it is no kubeconfig: %s is no list", name)
		} else if l != nil && l.Kind == yaml.SequenceNode && l.Style != yaml.FlowStyle && l.Column > 1 {
			c.indented = true
		}
	}
	return c, nil
}

// value is the value of key at the top.
func (c *config) value(key string) *yaml.Node { return value(c.root, key) }

func value(mapping *yaml.Node, key string) *yaml.Node {
	if mapping.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

func (c *config) current() string {
	if v := c.value(currentContext); v != nil {
		return v.Value
	}
	return ""
}

// dropCurrent takes the current context out, for that of another file to count.
func (c *config) dropCurrent() {
	for i := 0; i+1 < len(c.root.Content); i += 2 {
		if c.root.Content[i].Value == currentContext {
			c.root.Content = slices.Delete(c.root.Content, i, i+2)
			return
		}
	}
}

func (c *config) setCurrent(name string) {
	v := c.value(currentContext)
	if v == nil {
		v = &yaml.Node{}
		c.root.Content = append(c.root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: currentContext}, v)
	}
	line, head, foot := v.LineComment, v.HeadComment, v.FootComment
	v.SetString(name)
	v.LineComment, v.HeadComment, v.FootComment = line, head, foot
	if name == "" {
		v.Style = yaml.DoubleQuotedStyle
	}
}

// index is where the entry name is in list, -1 if it is not.
func index(list *yaml.Node, name string) int {
	if list == nil {
		return -1
	}
	return slices.IndexFunc(list.Content, func(e *yaml.Node) bool {
		v := value(e, "name")
		return v != nil && v.Value == name
	})
}

func (c *config) has(list, name string) bool { return index(c.value(list), name) >= 0 }

func (c *config) any(name string) bool {
	return slices.ContainsFunc(lists, func(list string) bool { return c.has(list, name) })
}

// set gives list the entry name with value under key.
func (c *config) set(list, name, key string, content map[string]any) error {
	e := &yaml.Node{}
	if err := e.Encode(map[string]any{"name": name, key: content}); err != nil {
		return err
	}
	l := c.value(list)
	if l == nil {
		l = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		c.root.Content = append(c.root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: list}, l)
	}
	if l.Kind != yaml.SequenceNode {
		// "clusters: null", as kubectl writes an empty list.
		*l = yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	}
	if len(l.Content) == 0 && c.root.Style != yaml.FlowStyle {
		l.Style = 0 // "[]" is an empty list only
	}
	if i := index(l, name); i >= 0 {
		l.Content[i] = e
	} else {
		l.Content = append(l.Content, e)
	}
	return nil
}

func (c *config) remove(list string, names []string) {
	l := c.value(list)
	if l == nil {
		return
	}
	l.Content = slices.DeleteFunc(l.Content, func(e *yaml.Node) bool {
		v := value(e, "name")
		return v != nil && slices.Contains(names, v.Value)
	})
	if len(l.Content) == 0 {
		l.Style = yaml.FlowStyle
	}
}

// others is what c has beside the entries names and the current context.
func (c *config) others(names []string) (map[string]any, error) {
	m := map[string]any{}
	if err := c.root.Decode(&m); err != nil {
		return nil, err
	}
	delete(m, currentContext)
	for _, list := range lists {
		entries, _ := m[list].([]any)
		entries = slices.DeleteFunc(slices.Clone(entries), func(e any) bool {
			entry, _ := e.(map[string]any)
			name, _ := entry["name"].(string)
			return slices.Contains(names, name)
		})
		if len(entries) == 0 {
			delete(m, list)
		} else {
			m[list] = entries
		}
	}
	return m, nil
}

// newMode is that of a file that is not there yet.
const newMode = 0o600

// edit changes the entries names of file, and its current context, under its lock.
func edit(file string, names []string, change func(*config) error) error {
	// A link stays one: what it leads to is replaced.
	if real, err := filepath.EvalSymlinks(file); err == nil {
		file = real
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	unlock, err := lock(file)
	if err != nil {
		return err
	}
	defer unlock()

	mode := fs.FileMode(newMode)
	raw, err := os.ReadFile(file)
	switch {
	case err == nil:
		info, err := os.Stat(file)
		if err != nil {
			return err
		}
		mode = info.Mode().Perm()
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	c, err := parse(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	was, err := parse(raw)
	if err != nil {
		return err
	}
	if err := change(c); err != nil {
		return err
	}
	text, err := c.text(raw)
	if err != nil {
		return err
	}
	if err := same(was, text, names); err != nil {
		return fmt.Errorf("%s is left as it was: %w", file, err)
	}
	return replace(file, text, mode)
}

// text is c as a file, indented as raw is.
func (c *config) text(raw []byte) ([]byte, error) {
	if c.root.Style == yaml.FlowStyle && bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		for _, n := range c.root.Content {
			flow(n)
		}
	}
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	if !c.indented {
		e.CompactSeqIndent()
	}
	if err := e.Encode(&c.document); err != nil {
		return nil, err
	}
	return b.Bytes(), e.Close()
}

// flow has n and all in it written as JSON is.
func flow(n *yaml.Node) {
	switch n.Kind {
	case yaml.MappingNode, yaml.SequenceNode:
		n.Style = yaml.FlowStyle
	case yaml.ScalarNode:
		if n.Tag == "!!str" || n.Tag == "" {
			n.Style = yaml.DoubleQuotedStyle
		}
	}
	for _, x := range n.Content {
		flow(x)
	}
}

// same checks that text has all that was had, in its order, but for the entries names and the
// current context.
func same(was *config, text []byte, names []string) error {
	now, err := parse(text)
	if err != nil {
		return err
	}
	a, err := was.others(names)
	if err != nil {
		return err
	}
	b, err := now.others(names)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(a, b) {
		return errors.New("the change would have changed other entries too")
	}
	return nil
}

func replace(file string, text []byte, mode fs.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }() // it is gone after the rename
	_, err = f.Write(text)
	if err := errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), file)
}

// Read is the current context of a kubeconfig that has its certificates in it, as name.
func Read(file, name, namespace string) (Context, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return Context{}, err
	}
	k := parsed{}
	if err := yaml.Unmarshal(raw, &k); err != nil {
		return Context{}, fmt.Errorf("%s: %w", file, err)
	}
	x := Context{Name: name, Namespace: namespace}
	for _, c := range k.Contexts {
		if c.Name != k.Current {
			continue
		}
		for _, cluster := range k.Clusters {
			if cluster.Name == c.Context.Cluster {
				x.Server = cluster.Cluster.Server
				x.CA, err = base64.StdEncoding.DecodeString(cluster.Cluster.CA)
			}
		}
		for _, user := range k.Users {
			if user.Name == c.Context.User && err == nil {
				if x.Certificate, err = base64.StdEncoding.DecodeString(user.User.Certificate); err == nil {
					x.Key, err = base64.StdEncoding.DecodeString(user.User.Key)
				}
			}
		}
	}
	if err != nil {
		return Context{}, fmt.Errorf("%s: %w", file, err)
	}
	if x.Server == "" || len(x.CA) == 0 || len(x.Certificate) == 0 || len(x.Key) == 0 {
		return Context{}, fmt.Errorf("%s has no current context with a server, its CA and a client certificate in it", file)
	}
	return x, nil
}

// parsed is what Read and a test need of a kubeconfig.
type parsed struct {
	Current  string `yaml:"current-context"`
	Clusters []struct {
		Name    string `yaml:"name"`
		Cluster struct {
			Server string `yaml:"server"`
			CA     string `yaml:"certificate-authority-data"`
		} `yaml:"cluster"`
	} `yaml:"clusters"`
	Contexts []struct {
		Name    string `yaml:"name"`
		Context struct {
			Cluster   string `yaml:"cluster"`
			User      string `yaml:"user"`
			Namespace string `yaml:"namespace"`
		} `yaml:"context"`
	} `yaml:"contexts"`
	Users []struct {
		Name string `yaml:"name"`
		User struct {
			Certificate string `yaml:"client-certificate-data"`
			Key         string `yaml:"client-key-data"`
		} `yaml:"user"`
	} `yaml:"users"`
}

/*
Copyright 2024-2025 the Unikorn Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package allocation

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/tree"
	"github.com/spf13/cobra"

	"github.com/nscaledev/unicli/pkg/factory"
	"github.com/nscaledev/unicli/pkg/flags"
	"github.com/nscaledev/unicli/pkg/util"
	"github.com/unikorn-cloud/core/pkg/constants"
	identityv1 "github.com/unikorn-cloud/identity/pkg/apis/unikorn/v1alpha1"
	regionv1 "github.com/unikorn-cloud/region/pkg/apis/unikorn/v1alpha1"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

func shortKind(kind string) string {
	if i := strings.IndexByte(kind, '.'); i >= 0 {
		return kind[:i]
	}
	return kind
}

type options struct {
	UnikornFlags *factory.UnikornFlags

	organization *flags.OrganizationFlags
}

func (o *options) AddFlags(cmd *cobra.Command, factory *factory.Factory) error {
	if err := o.organization.AddFlags(cmd, factory, false); err != nil {
		return err
	}

	return nil
}

func (o *options) validate(ctx context.Context, cli client.Client) error {
	if err := o.organization.Validate(ctx, cli); err != nil {
		return err
	}

	return nil
}

func Command(factory *factory.Factory) *cobra.Command {
	unikornFlags := &factory.UnikornFlags
	organizationFlags := flags.NewOrganizationFlags(unikornFlags)

	o := options{
		UnikornFlags: unikornFlags,
		organization: organizationFlags,
	}

	cmd := &cobra.Command{
		Use:   "allocation [name|id]",
		Short: "Show detailed information about an allocation",
		Aliases: []string{
			"alloc",
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return fmt.Errorf("exactly one allocation name or ID must be specified")
			}

			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()

			client, err := factory.Client()
			if err != nil {
				return err
			}

			if err := o.validate(ctx, client); err != nil {
				return err
			}

			if err := o.execute(ctx, client, args[0]); err != nil {
				return err
			}

			return nil
		},
	}

	if err := o.AddFlags(cmd, factory); err != nil {
		panic(err)
	}

	return cmd
}

func (o *options) execute(ctx context.Context, cli client.Client, identifier string) error {
	l := labels.Set{}

	if o.organization.Organization != nil {
		l[constants.OrganizationLabel] = o.organization.Organization.Name
	}

	namespaces := &corev1.NamespaceList{}
	if err := cli.List(ctx, namespaces); err != nil {
		return fmt.Errorf("failed to list namespaces: %w", err)
	}

	var allocation *identityv1.Allocation

	for _, namespace := range namespaces.Items {
		options := &client.ListOptions{
			LabelSelector: labels.SelectorFromSet(l),
			Namespace:     namespace.Name,
		}

		resources := &identityv1.AllocationList{}
		if err := cli.List(ctx, resources, options); err != nil {
			return fmt.Errorf("failed to list allocations in namespace %s: %w", namespace.Name, err)
		}

		for i := range resources.Items {
			resource := &resources.Items[i]
			if resource.Labels[constants.NameLabel] == identifier || resource.Name == identifier {
				allocation = resource
				break
			}
		}

		if allocation != nil {
			break
		}
	}

	if allocation == nil {
		return fmt.Errorf("allocation %s not found", identifier)
	}

	orgNames, err := util.CreateOrganizationNameMap(ctx, cli, o.UnikornFlags.IdentityNamespace)
	if err != nil {
		return fmt.Errorf("failed to list organizations: %w", err)
	}

	projectNames, err := util.CreateProjectNameMap(ctx, cli)
	if err != nil {
		return fmt.Errorf("failed to list projects: %w", err)
	}

	regions := &regionv1.RegionList{}
	if err := cli.List(ctx, regions, &client.ListOptions{Namespace: o.UnikornFlags.RegionNamespace}); err != nil {
		return fmt.Errorf("failed to list regions: %w", err)
	}

	regionNames := make(map[string]string)
	for _, region := range regions.Items {
		regionNames[region.Name] = region.Labels[constants.NameLabel]
	}

	orgID := allocation.Labels[constants.OrganizationLabel]
	orgName := orgNames[orgID]
	if orgName == "" {
		orgName = orgID
	}

	resourceKind := allocation.Labels[constants.ReferencedResourceKindLabel]
	resourceID := allocation.Labels[constants.ReferencedResourceIDLabel]

	info := util.LookupResourceInfo(ctx, cli, resourceKind, resourceID)

	resourceName := info.DisplayName
	if resourceName == "" {
		resourceName = resourceID
	}

	projName := projectNames[info.ProjectID]
	if projName == "" {
		projName = info.ProjectID
	}

	regionName := regionNames[info.RegionID]
	if regionName == "" {
		regionName = info.RegionID
	}

	labelStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("#1E3A8A"))

	valueStyle := lipgloss.NewStyle()

	// Build associated resource tree
	resourceTree := tree.New().
		Root("Associated Resource").
		Child(fmt.Sprintf("%s%s", labelStyle.Render("Kind:"), valueStyle.Render(shortKind(resourceKind)))).
		Child(fmt.Sprintf("%s%s", labelStyle.Render("Name:"), valueStyle.Render(resourceName))).
		Child(fmt.Sprintf("%s%s", labelStyle.Render("ID:"), valueStyle.Render(resourceID))).
		Child(fmt.Sprintf("%s%s", labelStyle.Render("Project:"), valueStyle.Render(projName))).
		Child(fmt.Sprintf("%s%s", labelStyle.Render("Region:"), valueStyle.Render(regionName)))

	// Build allocations tree with commitment and reservation details
	allocationsTree := tree.New().
		Root("Resource Allocations")

	for _, a := range allocation.Spec.Allocations {
		entryTree := tree.New().
			Root(a.Kind)

		if a.Committed != nil {
			entryTree.Child(fmt.Sprintf("%s%s", labelStyle.Render("Committed:"), valueStyle.Render(a.Committed.String())))
		}

		if a.Reserved != nil {
			entryTree.Child(fmt.Sprintf("%s%s", labelStyle.Render("Reserved:"), valueStyle.Render(a.Reserved.String())))
		}

		allocationsTree.Child(entryTree)
	}

	if len(allocation.Spec.Allocations) == 0 {
		allocationsTree.Child(valueStyle.Render("No allocations defined"))
	}

	t := tree.New().
		Root("Allocation").
		Child(
			tree.New().
				Root("Basic Information").
				Child(fmt.Sprintf("%s%s", labelStyle.Render("ID:"), valueStyle.Render(allocation.Name))),
		).
		Child(
			tree.New().
				Root("Organization").
				Child(fmt.Sprintf("%s%s", labelStyle.Render("ID:"), valueStyle.Render(orgID))).
				Child(fmt.Sprintf("%s%s", labelStyle.Render("Name:"), valueStyle.Render(orgName))),
		).
		Child(resourceTree).
		Child(allocationsTree)

	fmt.Println(t)

	return nil
}

package com.example.streammateseriessvc.app.commonData.controllers;

import com.example.streammateseriessvc.app.commonData.models.dtos.ActorLatestSeries;
import com.example.streammateseriessvc.app.feather.services.SeriesService;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RestController;

import java.util.List;

@RestController
public class ActorController {

    private final SeriesService seriesService;

    @Autowired
    public ActorController(SeriesService seriesService) {
        this.seriesService = seriesService;
    }

    @GetMapping("/actor/latest-series/{imdb_id}")
    public List<ActorLatestSeries> getActorLatestSeries(@PathVariable("imdb_id") String imdb_id) {
        List<ActorLatestSeries> actorLatestSeries = seriesService.getActorLatestSeries(imdb_id);
        System.out.println();
        return actorLatestSeries;
    }
}


package com.example.streammateseriessvc.app.feather.controllers;

import com.example.streammateseriessvc.app.commonData.models.dtos.CinemaRecordResponse;
import com.example.streammateseriessvc.app.commonData.models.entities.Actor;
import com.example.streammateseriessvc.app.feather.dtos.CheckForNewEpRequest;
import com.example.streammateseriessvc.app.feather.models.Series;
import com.example.streammateseriessvc.app.feather.services.SeriesService;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.data.domain.PageRequest;
import org.springframework.data.domain.Pageable;
import org.springframework.web.bind.annotation.*;

import java.io.IOException;
import java.util.List;
import java.util.UUID;

@RestController
public class SeriesController {
    private final SeriesService seriesService;

    @Autowired
    public SeriesController(SeriesService seriesService) {
        this.seriesService = seriesService;
    }

    @GetMapping(value = "/getSeriesByTmdbId/{tmdbId}")
    public Series getSeriesByTmdbId(@PathVariable("tmdbId") String tmdbId) {
        return this.seriesService.getSeriesByTmdbId(tmdbId);
    }

    @PostMapping(value = "/check-for-new-episodes", consumes = "application/json")
    public void checkForNewEpisodes(@RequestBody CheckForNewEpRequest checkForNewEpRequest) {

        try {
            seriesService.checkForNewEpisodes(checkForNewEpRequest);
        } catch (Exception exception) {
            exception.printStackTrace();
        }
    }

    @GetMapping("/search-series-matching-results/{searchTitle}")
    public List<CinemaRecordResponse> searchSeriesMatchingResults(@PathVariable(value = "searchTitle") String searchTitle) {
        List<CinemaRecordResponse> cinemaRecordResponses = seriesService.searchSeriesMatchingResults(searchTitle);
        return cinemaRecordResponses;
    }

    @GetMapping("/get-searched-series-count")
    public long getSearchedSeriesCount(@RequestParam String title) {
        return this.seriesService.getSearchedSeriesCount(title);
    }

    @GetMapping("/get-series-by-title")
    public List<CinemaRecordResponse> getSeriesByTitle(@RequestParam String title) {
        List<CinemaRecordResponse> moviesByTitle = this.seriesService.getSeriesByTitle(title);
        return moviesByTitle;
    }

    @GetMapping("/get-series-count-by-genre")
    public long findSeriesCountByGenre(@RequestParam String genres) {
        return this.seriesService.findSeriesCountByGenre(genres);
    }

    @GetMapping("/get-next-twenty-series-by-genre")
    public List<CinemaRecordResponse> getNextTwentySeriesByGenre(@RequestParam(defaultValue = "0") int page,
                                                                 @RequestParam(defaultValue = "20") int size,
                                                                 @RequestParam String receivedGenre) {

        Pageable pageable = PageRequest.of(page, size);  // Стандартен Pageable
        return this.seriesService.getNextTwentySeriesByGenre(receivedGenre, pageable);  // Предаваме жанра и Pageable на сървиса
    }

    @GetMapping("/get-next-thirty-series")
    public List<CinemaRecordResponse>  getEveryThirtySeries(@RequestParam(defaultValue = "0") int page,
                                                           @RequestParam(defaultValue = "30") int size) {

        System.out.println("Thread: " + Thread.currentThread() +
                " | Virtual: " + Thread.currentThread().isVirtual());

        Pageable pageable = PageRequest.of(page, size);
        System.out.println("Requested page: " + page + ", size: " + size);
        return seriesService.getEveryThirtySeries(pageable);
    }

    @GetMapping("/get-series-details")
    public Series getConcreteSeriesDetails(@RequestParam("id") String id) {
        Series series = this.seriesService.getSeriesByTmdbId(id);
        return series;
    }

    @GetMapping("/get-all-series-count")
    public long getAllSeriesCount()  {
        return this.seriesService.getAllSeriesCount();
    }

    @PostMapping("/search-series")
    public void searchSeries(@RequestParam String title) throws IOException, InterruptedException {
        this.seriesService.searchForSeries(title);
    }

    @GetMapping("/discover-series")
    public List<CinemaRecordResponse> discoverSeries(@RequestParam(required = false) String genre,
                                                      @RequestParam(required = false) String year,
                                                      @RequestParam(required = false) String actorName,
                                                      @RequestParam(required = false) String sort,
                                                      @RequestParam(defaultValue = "0") int page,
                                                      @RequestParam(defaultValue = "30") int size) {

        Pageable pageable = PageRequest.of(page, size);
        return seriesService.getDiscoverSeries(genre, year, actorName, sort, pageable);
    }

    @GetMapping("/discover-series-count")
    public long discoverSeriesCount(@RequestParam(required = false) String genre,
                                    @RequestParam(required = false) String year,
                                    @RequestParam(required = false) String actorName) {

        return seriesService.getDiscoverSeriesCount(genre, year, actorName);
    }

    @GetMapping("/suggest-series-actors")
    public List<Actor> suggestSeriesActors(@RequestParam String query) {
        return seriesService.suggestActors(query);
    }
}